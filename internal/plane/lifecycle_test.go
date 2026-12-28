package plane

import (
	"strings"
	"testing"

	"github.com/workflow-estate/DevicePlane/internal/repository"
	"github.com/workflow-estate/DevicePlane/sdk"
)

func TestLifecyclePlanning(t *testing.T) {
	target := sdk.FirmwareTarget{Backend: "nvme", Device: "/dev/nvme0", Serial: "lab", Slot: 2}
	d := Device{ID: "node", Provider: "linux-lifecycle", Owner: "host", Module: "fixture", Model: "lab", TargetID: TargetID(target), Current: Pair{Firmware: "1", Driver: "1"}}
	state := State{Fleet: true, Devices: map[string]Device{d.ID: d}}
	blob := sdk.Artifact{URL: "https://packages.invalid/data", SHA256: strings.Repeat("a", 64), Size: 4}
	fw := Bundle{Model: d.Model, FirmwareTarget: &target, From: d.Current, To: Pair{Firmware: "2", Driver: "1"}, Order: []string{"firmware"}, Artifacts: &sdk.Artifacts{Firmware: blob}, Signature: make([]byte, 64)}
	driver := Bundle{Model: d.Model, Module: d.Module, From: fw.To, To: Pair{Firmware: "2", Driver: "2"}, Order: []string{"driver"}, Artifacts: &sdk.Artifacts{Driver: blob}, Signature: make([]byte, 64)}
	entries := map[string]repository.Entry{}
	add := func(k string, b Bundle) {
		entries[k] = repository.Entry{Bundle: b, History: []repository.Decision{{Approved: true}}}
	}
	goal := Goal{Targets: []string{d.ID}, To: driver.To}
	reject := func() {
		t.Helper()
		if _, err := Prepare(goal, state, entries); err == nil {
			t.Fatal("unexpected plan")
		}
	}
	first := driver
	first.From = d.Current
	first.To.Firmware = "1"
	last := fw
	last.From = first.To
	last.To = driver.To
	add("runtime", first)
	add("later", last)
	reject()
	add("fw", fw)
	add("driver", driver)
	add("conflict", fw)
	reject()
	delete(entries, "conflict")
	p, err := Prepare(goal, state, entries)
	if err != nil {
		t.Fatal(err)
	}
	if err = state.Start(p); err != nil {
		t.Fatal(err)
	}
	for i, b := range []Bundle{fw, driver} {
		j := state.Next(d.ID)
		if j == nil || j.Step != i+1 || j.Bundle.To != b.To {
			t.Fatal(j)
		}
		if err = state.Finish(Result{Rollout: 1, ID: d.ID, Step: i + 1, Observed: b.To, Healthy: true}); err != nil {
			t.Fatal(err)
		}
	}
	if state.History[0].Status != "succeeded" || state.Devices[d.ID].Current != goal.To {
		t.Fatal(state)
	}
	state.Devices[d.ID] = d
	if err = state.Start(p); err != nil {
		t.Fatal(err)
	}
	if err = state.maintenance(Maintenance{Action: "stop", ID: d.ID, Step: 1, Rollout: 2}); err != nil {
		t.Fatal(err)
	}
	reject()
}
