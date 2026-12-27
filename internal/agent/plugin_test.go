package agent

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/workflow-estate/DevicePlane/internal/plane"
	"github.com/workflow-estate/DevicePlane/plugins/sim"
	"github.com/workflow-estate/DevicePlane/sdk"
)

func TestCapabilities(t *testing.T) {
	r, err := Builtins(t.TempDir(), false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = r.Discovery("pci"); err != nil {
		t.Fatal(err)
	}
	if _, err = r.Discovery("sim"); err == nil {
		t.Fatal("unexpected scanner")
	}
	for _, name := range []string{"pci", "unknown"} {
		if _, err = r.Updater(name); err == nil {
			t.Fatal("unexpected updater", name)
		}
	}
	if _, err = sdk.NewRegistry(sim.Plugin{}, sim.Plugin{}); err == nil {
		t.Fatal("duplicate registration")
	}
}

func job() plane.Job {
	from := sdk.Pair{Firmware: "1", Driver: "1"}
	return plane.Job{Rollout: 1, Device: sdk.Device{Provider: "sim", Model: "nic", Owner: "host", ID: "a", Current: from}, Bundle: sdk.Bundle{Model: "nic", From: from, To: sdk.Pair{Firmware: "2", Driver: "3"}, Order: []string{"firmware", "driver"}}}
}

func TestRejectedJobs(t *testing.T) {
	for _, change := range []func(*plane.Job){
		func(j *plane.Job) { j.Device.Provider = "pci" },
		func(j *plane.Job) { j.Device.Owner = "guest" },
		func(j *plane.Job) { j.Bundle.Order = []string{"driver", "driver"} },
		func(j *plane.Job) { j.Device.Current.Driver = "other" },
	} {
		j := job()
		change(&j)
		if _, err := Simulate(j, false); err == nil {
			t.Fatal("accepted", j)
		}
	}
}

type brokenPlugin struct{ sim.Plugin }

func (p brokenPlugin) Open(ctx context.Context, d sdk.Device, b sdk.Bundle) (sdk.Session, error) {
	s, err := p.Plugin.Open(ctx, d, b)
	return brokenSession{s}, err
}

type brokenSession struct{ sdk.Session }

func (brokenSession) ApplyDriver(context.Context) error { return errors.New("partial update") }
func (brokenSession) Rollback(context.Context) error    { return errors.New("cannot restore") }

func TestFailedRecoveryDoesNotResume(t *testing.T) {
	r, err := sdk.NewRegistry(brokenPlugin{})
	if err != nil {
		t.Fatal(err)
	}
	result, err := Execute(context.Background(), r, job())
	if err != nil || result.Healthy || !slices.Contains(result.Steps, "rollback") || slices.Contains(result.Steps, "resume") || slices.Contains(result.Steps, "activate") {
		t.Fatal(result, err)
	}
}

func TestIsolatedSessions(t *testing.T) {
	j := job()
	ctx := context.Background()
	p := sim.Plugin{}
	first, err := p.Open(ctx, j.Device, j.Bundle)
	if err != nil {
		t.Fatal(err)
	}
	second, err := p.Open(ctx, j.Device, j.Bundle)
	if err != nil {
		t.Fatal(err)
	}
	if first.ApplyFirmware(ctx) == nil {
		t.Fatal("applied before drain")
	}
	if first.Quiesce(ctx) != nil || first.ApplyFirmware(ctx) != nil || first.Activate(ctx) == nil {
		t.Fatal("partial staging gate")
	}
	if first.ApplyDriver(ctx) != nil || first.Activate(ctx) != nil {
		t.Fatal("activation failed")
	}
	if got, err := second.Verify(ctx); err != nil || got != j.Bundle.From {
		t.Fatal("shared state", got, err)
	}
}
