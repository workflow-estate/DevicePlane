package main

import (
	"context"
	"errors"
	"github.com/workflow-estate/DevicePlane/internal/plane"
	"github.com/workflow-estate/DevicePlane/sdk"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestLifecycleExecution(t *testing.T) {
	for _, mode := range []string{"success", "more", "drain", "health", "resume", "update", "stale", "approval", "reboot", "reconcile", "mismatch"} {
		t.Run(mode, func(t *testing.T) {
			j := plane.Job{Rollout: 1, Step: 1, Count: 1, Device: sdk.Device{ID: "a", Current: sdk.Pair{Driver: "1", Firmware: "1"}}, Bundle: sdk.Bundle{To: sdk.Pair{Driver: "1", Firmware: "2"}}}
			if mode == "more" {
				j.Count = 2
			}
			if mode == "reconcile" {
				j.Claimed = true
			}
			var calls []string
			current := j.Device
			if mode == "stale" {
				current.Current.Driver = "other"
			}
			event := func(s string) error {
				calls = append(calls, s)
				if mode == s {
					return errors.New(s)
				}
				return nil
			}
			op := operation{
				hook:    func(_ context.Context, s string) error { return event(s) },
				confirm: func() error { return event("approval") },
				probe:   func(context.Context) (sdk.Device, error) { return current, nil },
				update: func(context.Context) (bool, error) {
					if mode != "mismatch" {
						current.Current = j.Bundle.To
					}
					return mode == "reboot", event("update")
				},
				reconcile: func(context.Context) error { current.Current = j.Bundle.To; return event("reconcile") },
			}
			r, pending, err := op.execute(context.Background(), j)
			if mode == "reboot" {
				if !pending || r.Healthy || err != nil || slices.Contains(calls, "resume") {
					t.Fatal(r, calls, err)
				}
				j.Claimed = true
				r, pending, err = op.execute(context.Background(), j)
				if !slices.Equal(calls, []string{"drain", "approval", "update", "drain", "approval", "reconcile", "health", "approval", "resume"}) {
					t.Fatal(calls)
				}
			}
			ok := mode == "success" || mode == "more" || mode == "reboot"
			if (err == nil) != ok || r.Healthy != ok || pending {
				t.Fatal(r, calls, err)
			}
			if (mode == "drain" || mode == "approval" || mode == "stale" || mode == "reconcile") && slices.Contains(calls, "update") {
				t.Fatal("unexpected write")
			}
			if mode == "more" && slices.Contains(calls, "resume") {
				t.Fatal("early resume")
			}
			if !ok && !slices.Contains(r.Steps, "quarantined") {
				t.Fatal(r)
			}
		})
	}
}
func TestProgress(t *testing.T) {
	path := filepath.Join(t.TempDir(), "progress")
	c := plane.Claim{ID: "host", Step: 1, Rollout: 3}
	p := checkpoint{Claim: c, Boot: "old", Release: "a"}
	if checkResume(p, c, "a", "old", true) == nil || checkResume(p, c, "b", "new", true) == nil || checkResume(p, c, "a", "new", false) == nil || checkResume(p, c, "a", "new", true) != nil {
		t.Fatal("boot guard")
	}
	p.Result = &plane.Result{ID: c.ID, Step: c.Step, Rollout: c.Rollout}
	if err := saveCheckpoint(path, p); err != nil {
		t.Fatal(err)
	}
	if deliver(path, p.Result, func(string, any, any) error { return errors.New("offline") }) == nil {
		t.Fatal("lost report")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	if err := deliver(path, p.Result, func(string, any, any) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("not acknowledged")
	}
}
