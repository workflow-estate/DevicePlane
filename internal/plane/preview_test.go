package plane_test

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/workflow-estate/DevicePlane/internal/plane"
	"github.com/workflow-estate/DevicePlane/planner"
	"github.com/workflow-estate/DevicePlane/sdk"
)

func TestPreviewReadOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	api, err := plane.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	req, err := os.ReadFile("../../examples/host-plan.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		data []byte
		code int
	}{{req, 200}, {[]byte("{}"), 422}, {[]byte(`{"other":1}`), 400}} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/v1/plan", bytes.NewReader(tc.data))
		r.Header.Set("Content-Type", "application/json")
		api.ServeHTTP(w, r)
		if w.Code != tc.code {
			t.Fatal(w.Code, w.Body.String())
		}
		if w.Code == 200 {
			var plan planner.Plan
			if err := json.Unmarshal(w.Body.Bytes(), &plan); err != nil || plan.HostReboots != 1 || plan.DeviceResets != 1 || len(plan.Rounds) != 2 {
				t.Fatal(plan, err)
			}
		}
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("preview wrote controller state", err)
	}
}

func TestCompatibilityPolicy(t *testing.T) {
	data, err := os.ReadFile("../../examples/compatible-rollout.json")
	if err != nil {
		t.Fatal(err)
	}
	var p plane.Plan
	if err := json.Unmarshal(data, &p); err != nil {
		t.Fatal(err)
	}
	s := plane.State{Devices: map[string]plane.Device{}}
	for _, id := range p.Targets {
		if err := s.Register(plane.Device{ID: id, Model: p.Bundle.Model, Provider: "sim", Owner: "host", Current: p.Bundle.From}); err != nil {
			t.Fatal(err)
		}
	}
	bad := p
	bad.Bundle.Order = []string{"firmware", "driver"}
	if s.Start(bad) == nil {
		t.Fatal("unsafe order accepted")
	}
	bad = p
	bad.Bundle.Transitions = []sdk.Transition{}
	if s.Start(bad) == nil {
		t.Fatal("empty policy accepted")
	}
	bad.Bundle.Transitions = append([]sdk.Transition(nil), p.Bundle.Transitions...)
	bad.Bundle.Transitions[0].Activation = "device-reset"
	if s.Start(bad) == nil {
		t.Fatal("reset silently treated as live")
	}
	if err := s.Start(p); err != nil {
		t.Fatal(err)
	}
}
