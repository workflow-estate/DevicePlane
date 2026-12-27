// Package planner builds deterministic, read-only maintenance plans for one host.
package planner

import (
	"errors"
	"fmt"
	"strings"

	"github.com/workflow-estate/DevicePlane/sdk"
)

type Request struct {
	Host    string   `json:"host"`
	Devices []Device `json:"devices"`
}
type Device struct {
	ID          string           `json:"id"`
	Model       string           `json:"model"`
	From        sdk.Pair         `json:"from"`
	To          sdk.Pair         `json:"to"`
	After       []string         `json:"after,omitempty"`
	Transitions []sdk.Transition `json:"transitions"`
}
type Change struct {
	Device    string `json:"device"`
	Model     string `json:"model"`
	Component string `json:"component"`
	sdk.Transition
}

// Each round completes sequential changes first, then stages the reboot group.
// All members of a group must verify after a single shared host reboot.
type Round struct {
	Sequential  []Change `json:"sequential,omitempty"`
	RebootGroup []Change `json:"reboot_group,omitempty"`
}
type Plan struct {
	Host         string  `json:"host"`
	HostReboots  int     `json:"host_reboots"`
	DeviceResets int     `json:"device_resets"`
	Rounds       []Round `json:"rounds"`
}

func Build(req Request) (Plan, error) {
	if strings.TrimSpace(req.Host) == "" || len(req.Devices) == 0 {
		return Plan{}, errors.New("host and devices required")
	}
	devices := map[string]Device{}
	for _, d := range req.Devices {
		if strings.TrimSpace(d.ID) == "" || strings.TrimSpace(d.Model) == "" || !d.From.Valid() || !d.To.Valid() {
			return Plan{}, fmt.Errorf("invalid device identity or versions for %q", d.ID)
		}
		if _, ok := devices[d.ID]; ok {
			return Plan{}, fmt.Errorf("duplicate device %q", d.ID)
		}
		devices[d.ID] = d
	}
	plan := Plan{Host: req.Host, Rounds: []Round{}}
	// A dependent starts after its prerequisites finish and verify.
	done := map[string]int{}
	visiting := map[string]bool{}
	var visit func(string) (int, error)
	visit = func(id string) (int, error) {
		if end, ok := done[id]; ok {
			return end, nil
		}
		if visiting[id] {
			return 0, fmt.Errorf("dependency cycle at %q", id)
		}
		d, ok := devices[id]
		if !ok {
			return 0, fmt.Errorf("unknown prerequisite %q", id)
		}
		visiting[id] = true
		round := 0
		for _, dep := range d.After {
			end, err := visit(dep)
			if err != nil {
				return 0, err
			}
			round = max(round, end)
		}
		path, err := route(d)
		if err != nil {
			return 0, fmt.Errorf("%s: %w", id, err)
		}
		for _, t := range path {
			for len(plan.Rounds) <= round {
				plan.Rounds = append(plan.Rounds, Round{})
			}
			r := &plan.Rounds[round]
			c := Change{Device: id, Model: d.Model, Component: t.Component(), Transition: t}
			if reboot(t) {
				if len(r.RebootGroup) == 0 {
					plan.HostReboots++
				}
				r.RebootGroup = append(r.RebootGroup, c)
				round++
			} else {
				if t.Activation == "device-reset" {
					plan.DeviceResets++
				}
				r.Sequential = append(r.Sequential, c)
			}
		}
		delete(visiting, id)
		done[id] = round
		return round, nil
	}
	for _, d := range req.Devices {
		if _, err := visit(d.ID); err != nil {
			return Plan{}, err
		}
	}
	return plan, nil
}
