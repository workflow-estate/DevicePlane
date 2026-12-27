package plane_test

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"

	"github.com/workflow-estate/DevicePlane/internal/agent"
	"github.com/workflow-estate/DevicePlane/internal/plane"
)

var before = plane.Pair{Firmware: "1", Driver: "1"}
var after = plane.Pair{Firmware: "2", Driver: "3"}

func fixture() (plane.State, plane.Plan) {
	s := plane.State{Devices: map[string]plane.Device{}}
	for _, id := range []string{"a", "b"} {
		s.Devices[id] = plane.Device{ID: id, Model: "nic", Owner: "hypervisor", Provider: "sim", Current: before}
	}
	return s, plane.Plan{Bundle: plane.Bundle{Model: "nic", From: before, To: after, Order: []string{"driver", "firmware"}}, Targets: []string{"a", "b"}}
}

func TestRollout(t *testing.T) {
	for _, fail := range []bool{false, true} {
		s, p := fixture()
		if s.Start(p) != nil || s.Start(p) == nil || s.Next("b") != nil {
			t.Fatal("canary gate")
		}
		v, err := agent.Simulate(*s.Next("a"), fail)
		if err != nil || v.Steps[2] != "apply driver" {
			t.Fatal(err, v)
		}
		if s.Finish(v) != nil || s.Finish(v) != nil || len(s.History[0].Results) != 1 {
			t.Fatal("replay")
		}
		if fail {
			if s.Next("b") != nil || s.Devices["a"].Current != before || s.History[0].Status != "failed" {
				t.Fatal("failed canary advanced or failed to roll back")
			}
			continue
		}
		v, err = agent.Simulate(*s.Next("b"), false)
		if err != nil || s.Finish(v) != nil || s.History[0].Status != "succeeded" || s.Devices["b"].Current != after {
			t.Fatal(v)
		}
	}
}

func TestPreflight(t *testing.T) {
	for _, change := range []func(*plane.Device, *plane.Plan){
		func(d *plane.Device, p *plane.Plan) { d.Owner = "guest" },
		func(d *plane.Device, p *plane.Plan) { d.Provider = "pci" },
		func(d *plane.Device, p *plane.Plan) { d.Model = "other" },
		func(d *plane.Device, p *plane.Plan) { d.Current.Driver = "unknown" },
		func(d *plane.Device, p *plane.Plan) { p.Bundle.Order = []string{"driver", "driver"} },
		func(d *plane.Device, p *plane.Plan) { p.Targets = []string{"a", "a"} },
		func(d *plane.Device, p *plane.Plan) { p.Targets = []string{"a", "missing"} },
	} {
		s, p := fixture()
		d := s.Devices["b"]
		change(&d, &p)
		s.Devices["b"] = d
		if s.Start(p) == nil || s.Next("a") != nil {
			t.Fatal("unsafe plan accepted", p, d)
		}
	}
}

func TestReports(t *testing.T) {
	s, p := fixture()
	if err := s.Start(p); err != nil {
		t.Fatal(err)
	}
	v := plane.Result{Rollout: 1, ID: "b", Healthy: true, Observed: after}
	if s.Finish(v) == nil {
		t.Fatal("out of order")
	}
	v.ID = "a"
	v.Rollout = 2
	if s.Finish(v) == nil {
		t.Fatal("stale")
	}
	v.Rollout = 1
	v.Observed.Driver = "wrong"
	if s.Finish(v) != nil || s.History[0].Status != "failed" {
		t.Fatal("version drift ignored")
	}
}

func TestConcurrentStartAndRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	api, err := plane.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	post := func(route string, x any) int {
		b, _ := json.Marshal(x)
		w := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/v1/"+route, bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		api.ServeHTTP(w, req)
		return w.Code
	}
	s, p := fixture()
	for _, d := range s.Devices {
		if post("devices", d) != 204 {
			t.Fatal(d)
		}
	}
	var wg sync.WaitGroup
	codes := make(chan int, 2)
	for range 2 {
		wg.Add(1)
		go func() { defer wg.Done(); codes <- post("rollouts", p) }()
	}
	wg.Wait()
	if <-codes+<-codes != 204+409 {
		t.Fatal("expected one conflict")
	}
	if post("results", plane.Result{ID: "a", Rollout: 1, Observed: after, Healthy: true}) != 204 {
		t.Fatal("report")
	}
	api, err = plane.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	api.ServeHTTP(w, httptest.NewRequest("GET", "/v1/job?id=b", nil))
	var j plane.Job
	if json.Unmarshal(w.Body.Bytes(), &j) != nil || j.Device.ID != "b" {
		t.Fatal(w.Body.String())
	}
}
