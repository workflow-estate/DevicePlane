package plane

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"

	"github.com/workflow-estate/DevicePlane/internal/artifact"
	"github.com/workflow-estate/DevicePlane/sdk"
)

func compatible(fleet bool, d Device, b Bundle) bool {
	if fleet {
		return d.Provider == "linux-driver" && d.Owner == "host" && b.Module != "" && d.Module == b.Module
	}
	return d.Provider == "sim" && (d.Owner == "host" || d.Owner == "hypervisor")
}

var agentID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,80}$`)

type Claim struct {
	ID      string `json:"id"`
	Rollout int    `json:"rollout"`
}

// DriverFleet owns a dedicated snapshot. Never promote unauthenticated inventory.
func (a *API) DriverFleet(key ed25519.PublicKey) (http.Handler, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	var s State
	if len(key) != ed25519.PublicKeySize || json.Unmarshal(a.data, &s) != nil || (!s.Fleet && (len(s.Devices) != 0 || len(s.History) != 0)) {
		return nil, errors.New("require empty or driver fleet state and a release key")
	}
	s.Fleet = true
	data, err := json.Marshal(s)
	if err != nil {
		return nil, err
	}
	if err = a.save(data); err != nil {
		return nil, err
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS == nil || len(r.TLS.VerifiedChains) == 0 || len(r.TLS.PeerCertificates) == 0 || len(r.TLS.PeerCertificates[0].URIs) != 1 {
			http.Error(w, "missing fleet identity", 403)
			return
		}
		uri := r.TLS.PeerCertificates[0].URIs[0].String()
		const prefix = "spiffe://deviceplane/agent/"
		id := strings.TrimPrefix(uri, prefix)
		operator := uri == "spiffe://deviceplane/operator"
		if !operator && (id == uri || !agentID.MatchString(id)) {
			http.Error(w, "invalid identity", 403)
			return
		}
		var d Device
		var p Plan
		var c Claim
		var v Result
		var body any
		route := r.Method + " " + r.URL.Path
		switch {
		case operator && route == "GET /v1/state":
		case operator && route == "POST /v1/rollouts":
			body = &p
		case !operator && route == "POST /v1/devices":
			body = &d
		case !operator && route == "GET /v1/job" && r.URL.Query().Get("id") == id:
		case !operator && route == "POST /v1/claim":
			body = &c
		case !operator && route == "POST /v1/results":
			body = &v
		default:
			http.Error(w, "forbidden", 403)
			return
		}
		if body != nil {
			if err := decode(w, r, body); err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		var state State
		if json.Unmarshal(a.data, &state) != nil || !state.Fleet {
			http.Error(w, "invalid fleet state", 500)
			return
		}
		if body == nil {
			w.Header().Set("Content-Type", "application/json")
			if operator {
				w.Write(a.data)
			} else {
				json.NewEncoder(w).Encode(state.Next(id))
			}
			return
		}
		if err := state.mutateFleet(id, body, artifact.Cache{Key: key}); err != nil {
			http.Error(w, err.Error(), 409)
			return
		}
		data, err := json.Marshal(state)
		if err != nil || a.save(data) != nil {
			http.Error(w, "cannot persist state", 500)
			return
		}
		w.WriteHeader(204)
	}), nil
}

func (s *State) mutateFleet(id string, body any, cache artifact.Cache) error {
	blocked := errors.New("invalid fleet identity, assignment or state")
	switch x := body.(type) {
	case *Device:
		if x.ID != id || x.Provider != "linux-driver" || x.Owner != "host" || x.Model == "" || !sdk.ValidModuleName(x.Module) || !x.Current.Valid() {
			return blocked
		}
		if old, ok := s.Devices[id]; ok && old != *x {
			if s.active() != nil || old.Model != x.Model || old.Module != x.Module {
				return blocked
			}
		}
		s.Devices[id] = *x
		return nil
	case *Plan:
		if x.Bundle.Module == "" || cache.Authenticate(x.Bundle) != nil {
			return errors.New("signed module release required")
		}
		return s.Start(*x)
	case *Claim:
		j := s.Next(id)
		if x.ID != id || j == nil || j.Rollout != x.Rollout || s.active().Claimed {
			return blocked
		}
		s.active().Claimed = true
		return nil
	case *Result:
		if x.ID != id || (x.Healthy && (len(x.Steps) != 1 || x.Steps[0] != "updated")) {
			return blocked
		}
		if j := s.Next(id); j != nil && j.Rollout == x.Rollout && !s.active().Claimed {
			return blocked
		}
		return s.Finish(*x)
	}
	return blocked
}
