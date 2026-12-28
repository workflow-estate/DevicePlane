package plane

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/workflow-estate/DevicePlane/internal/artifact"
	"github.com/workflow-estate/DevicePlane/internal/repository"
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
	Step    int    `json:"step,omitempty"`
	ID      string `json:"id"`
	Rollout int    `json:"rollout"`
}

func (a *API) ManagedFleet(key ed25519.PublicKey, m *repository.Manager) (http.Handler, error) {
	if m == nil {
		return nil, errors.New("repository manager required")
	}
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
	// One target is eligible at a time. A fresh poll renews its download window.
	var grant struct {
		release string
		id      string
		rollout int
		until   time.Time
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
		var action Maintenance
		var v Result
		var body any
		route := r.Method + " " + r.URL.Path
		q := r.URL.Query()
		switch {
		case operator && route == "GET /v1/approval":
			if !m.ApprovedID(q.Get("release")) {
				http.Error(w, "release not approved", 403)
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(q.Get("release"))
			return
		case operator && route == "GET /v1/catalog":
			m.Catalog(w)
			return
		case operator && (route == "POST /v1/approve" || route == "POST /v1/revoke"):
			a.mu.Lock()
			if route == "POST /v1/revoke" && grant.release == q.Get("release") {
				grant.until = time.Time{}
			}
			err := m.Decide(q.Get("release"), r.TLS.PeerCertificates[0].SerialNumber.String(), route == "POST /v1/approve")
			a.mu.Unlock()
			if err != nil {
				http.Error(w, "decision failed", 409)
				return
			}
			w.WriteHeader(204)
			return
		case route == "GET /v1/artifacts":
			release := q.Get("release")
			if !operator {
				a.mu.Lock()
				var state State
				err := json.Unmarshal(a.data, &state)
				window := grant
				a.mu.Unlock()
				j := state.Next(id)
				if err != nil || j == nil || window.release != release || window.id != id || window.rollout != j.Rollout || !time.Now().Before(window.until) || repository.ID(j.Bundle) != release {
					http.Error(w, "no assignment", 403)
					return
				}
			}
			m.Serve(w, r, release, q.Get("sha256"))
			return
		}
		switch {
		case operator && route == "GET /v1/state":
		case operator && route == "POST /v1/maintenance":
			body = &action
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
				j := state.Next(id)
				if j != nil {
					if !m.Approved(j.Bundle) {
						http.Error(w, "release not approved", 403)
						return
					}
					grant.release = repository.ID(j.Bundle)
					grant.id, grant.rollout, grant.until = id, j.Rollout, time.Now().Add(5*time.Minute)
					j.Mirrored = true
				}
				json.NewEncoder(w).Encode(j)
			}
			return
		}
		if body == &p && !p.every(m.Approved) {
			http.Error(w, "release not approved", 409)
			return
		}
		if body == &c {
			j := state.Next(id)
			if j == nil || !m.Approved(j.Bundle) {
				http.Error(w, "release not approved", 409)
				return
			}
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
	case *Maintenance:
		return s.maintenance(*x)
	case *Device:
		if x.ID != id || (x.Provider != "linux-driver" && (x.Provider != "linux-lifecycle" || len(x.TargetID) != 64)) || x.Owner != "host" || x.Model == "" || !sdk.ValidModuleName(x.Module) || !x.Current.Valid() {
			return blocked
		}
		if old, ok := s.Devices[id]; ok && old != *x {
			upgrade := old.Provider == "linux-driver" && x.Provider == "linux-lifecycle"
			if s.active() != nil || old.Model != x.Model || old.Module != x.Module || !upgrade && (old.Provider != x.Provider || old.TargetID != x.TargetID) {
				return blocked
			}
		}
		s.Devices[id] = *x
		return nil
	case *Plan:
		if (x.Sequences == nil && x.Bundle.Module == "") || !x.every(func(b Bundle) bool { return cache.Authenticate(b) == nil }) {
			return errors.New("signed hardware releases required")
		}
		return s.Start(*x)
	case *Claim:
		j := s.Next(id)
		if x.ID != id || j == nil || j.Rollout != x.Rollout || j.Step != x.Step || s.active().Claimed {
			return blocked
		}
		s.active().Claimed = true
		return nil
	case *Result:
		if x.ID != id || (x.Healthy && ((x.Step == 0 && (len(x.Steps) != 1 || x.Steps[0] != "updated")) || (x.Step > 0 && !slices.Equal(x.Steps, []string{"drained", "verified", "healthy"})))) {
			return blocked
		}
		if j := s.Next(id); j != nil && j.Rollout == x.Rollout && j.Step == x.Step && !s.active().Claimed {
			return blocked
		}
		return s.Finish(*x)
	}
	return blocked
}
