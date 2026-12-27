package agent

import (
	"context"
	"errors"

	"github.com/workflow-estate/DevicePlane/internal/artifact"
	"github.com/workflow-estate/DevicePlane/internal/plane"
	"github.com/workflow-estate/DevicePlane/plugins/pci"
	"github.com/workflow-estate/DevicePlane/plugins/sim"
	"github.com/workflow-estate/DevicePlane/sdk"
)

func Builtins(root string, fail bool) (*sdk.Registry, error) {
	return sdk.NewRegistry(pci.Plugin{Root: root}, sim.Plugin{FailHealth: fail})
}

// PCI keeps the original scanner entry point for local callers.
func PCI(root, node, owner string) ([]plane.Device, error) {
	return (pci.Plugin{Root: root}).Discover(context.Background(), node, owner)
}

func Simulate(j plane.Job, fail bool) (plane.Result, error) {
	registry, err := Builtins("", fail)
	if err != nil {
		return plane.Result{}, err
	}
	return Execute(context.Background(), registry, j)
}

// Execute rejects non-simulator jobs even if a new updater is registered.
// Once a session starts, report failures to the controller to stop the rollout.
func Execute(ctx context.Context, registry *sdk.Registry, j plane.Job) (plane.Result, error) {
	return ExecuteWithCache(ctx, registry, j, nil)
}

// ExecuteWithCache requires signed artifacts when a trust key is configured.
func ExecuteWithCache(ctx context.Context, registry *sdk.Registry, j plane.Job, cache *artifact.Cache) (plane.Result, error) {
	d := j.Device
	if j.Bundle.FirmwareTarget != nil || j.Bundle.Module != "" || d.Provider != "sim" || (d.Owner != "host" && d.Owner != "hypervisor") || d.Model != j.Bundle.Model || d.Current != j.Bundle.From {
		return plane.Result{}, errors.New("incompatible or unauthorised job")
	}
	if err := j.Bundle.Validate(); err != nil {
		return plane.Result{}, err
	}
	updater, err := registry.Updater(d.Provider)
	if err != nil {
		return plane.Result{}, err
	}
	r := plane.Result{ID: d.ID, Rollout: j.Rollout, Observed: d.Current, Steps: []string{"preflight"}}
	if cache != nil || j.Bundle.Artifacts != nil {
		if cache == nil {
			r.Steps = append(r.Steps, "artifact verification failed: no trust key")
			return r, nil
		}
		j.Bundle, err = cache.Stage(ctx, j.Bundle)
		if err != nil {
			r.Steps = append(r.Steps, "artifact verification failed: "+err.Error())
			return r, nil
		}
		r.Steps = append(r.Steps, "verified firmware and driver")
	}
	session, err := updater.Open(ctx, d, j.Bundle)
	if err != nil {
		return plane.Result{}, err
	}

	step := func(name string, fn func(context.Context) error) bool {
		r.Steps = append(r.Steps, name)
		if err := fn(ctx); err != nil {
			r.Steps = append(r.Steps, name+" failed: "+err.Error())
			return false
		}
		return true
	}
	verify := func(name string, want sdk.Pair) bool {
		return step(name, func(ctx context.Context) error {
			observed, err := session.Verify(ctx)
			r.Observed = observed
			if err != nil {
				return err
			}
			if observed != want {
				return errors.New("version mismatch")
			}
			return nil
		})
	}
	if !step("drain", session.Quiesce) {
		return r, nil
	}
	applied := true
	for _, part := range j.Bundle.Order {
		fn := session.ApplyDriver
		if part == "firmware" {
			fn = session.ApplyFirmware
		}
		if !step("apply "+part, fn) {
			applied = false
			break
		}
	}
	if applied && step("activate", session.Activate) && verify("verify", j.Bundle.To) {
		r.Healthy = step("resume", session.Resume)
	} else if step("rollback", session.Rollback) && verify("verify recovery", j.Bundle.From) {
		step("resume", session.Resume)
	}
	return r, nil
}
