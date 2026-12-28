package plane

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"sync"

	"github.com/workflow-estate/DevicePlane/planner"
)

// Each mutation works on a private snapshot. Publish only after atomic replacement.
type API struct {
	mu   sync.Mutex
	path string
	data []byte
}

func Open(path string) (*API, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		data = []byte(`{"devices":{},"rollouts":[]}`)
	} else if err != nil {
		return nil, err
	}
	var s State
	if json.Unmarshal(data, &s) != nil || s.Devices == nil {
		return nil, errors.New("invalid state file")
	}
	return &API{path: path, data: data}, nil
}

func (a *API) save(data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(a.path), ".deviceplane-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	if err = os.Rename(f.Name(), a.path); err == nil {
		a.data = data
		dir, e := os.Open(filepath.Dir(a.path))
		if e != nil {
			return e
		}
		defer dir.Close()
		return dir.Sync()
	}
	return err
}

func decode(w http.ResponseWriter, r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.Decode(new(any)) != io.EOF {
		return errors.New("expected one JSON object")
	}
	return nil
}

func (a *API) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var d Device
	var p Plan
	var v Result
	var preview planner.Request
	var body any
	switch r.Method + " " + r.URL.Path {
	case "GET /v1/state", "GET /v1/job":
	case "POST /v1/plan":
		body = &preview
	case "POST /v1/devices":
		body = &d
	case "POST /v1/rollouts":
		body = &p
	case "POST /v1/results":
		body = &v
	default:
		http.NotFound(w, r)
		return
	}
	if body != nil {
		if media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); media != "application/json" {
			http.Error(w, "expected application/json", http.StatusUnsupportedMediaType)
			return
		}
		if err := decode(w, r, body); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
	}
	if body == &preview {
		plan, err := planner.Build(preview)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(plan)
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	var s State
	if err := json.Unmarshal(a.data, &s); err != nil {
		http.Error(w, "invalid state", 500)
		return
	}
	if s.Fleet {
		http.Error(w, "fleet state requires mTLS", 403)
		return
	}
	var err error
	switch body {
	case &d:
		err = s.Register(d)
	case &p:
		err = s.Start(p)
	case &v:
		err = s.Finish(v)
	default:
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/state" {
			w.Write(a.data)
		} else {
			json.NewEncoder(w).Encode(s.Next(r.URL.Query().Get("id")))
		}
		return
	}
	if err != nil {
		http.Error(w, err.Error(), 409)
		return
	}
	data, err := json.Marshal(s)
	if err != nil || a.save(data) != nil {
		http.Error(w, "cannot persist state", 500)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
