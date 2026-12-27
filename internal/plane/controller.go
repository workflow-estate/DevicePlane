// Package plane models a serial rollout. The first target is the canary.
package plane

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

type Pair struct {
	Firmware string `json:"firmware"`
	Driver   string `json:"driver"`
}

func (p Pair) valid() bool {
	return strings.TrimSpace(p.Firmware) != "" && strings.TrimSpace(p.Driver) != ""
}

type Device struct {
	ID       string `json:"id"`
	Model    string `json:"model"`
	Owner    string `json:"owner"`
	Provider string `json:"provider"`
	Current  Pair   `json:"current"`
	Module   string `json:"module,omitempty"`
}

type Bundle struct {
	Model string   `json:"model"`
	From  Pair     `json:"from"`
	To    Pair     `json:"to"`
	Order []string `json:"order"`
}

type Plan struct {
	Bundle  Bundle   `json:"bundle"`
	Targets []string `json:"targets"`
}

type Job struct {
	Rollout int    `json:"rollout"`
	Device  Device `json:"device"`
	Bundle  Bundle `json:"bundle"`
}

type Result struct {
	Rollout  int      `json:"rollout"`
	ID       string   `json:"id"`
	Observed Pair     `json:"observed"`
	Healthy  bool     `json:"healthy"`
	Steps    []string `json:"steps"`
}

type Rollout struct {
	ID int `json:"id"`
	Plan
	Status  string   `json:"status"`
	Results []Result `json:"results"`
}

type State struct {
	Devices map[string]Device `json:"devices"`
	History []Rollout         `json:"rollouts"`
}

func (s *State) active() *Rollout {
	if n := len(s.History); n > 0 && s.History[n-1].Status == "running" {
		return &s.History[n-1]
	}
	return nil
}

func (s *State) Register(d Device) error {
	if d.ID == "" || d.Model == "" || d.Owner == "" {
		return errors.New("missing device identity")
	}
	switch d.Provider {
	case "sim":
		if !d.Current.valid() {
			return errors.New("missing simulated versions")
		}
	case "pci":
	default:
		return errors.New("unknown provider")
	}
	if old, ok := s.Devices[d.ID]; ok {
		if old == d {
			return nil
		}
		if old.Provider != "pci" || d.Provider != "pci" || old.Owner != d.Owner {
			return errors.New("device already registered with different metadata")
		}
	}
	s.Devices[d.ID] = d
	return nil
}

func (s *State) Start(p Plan) error {
	if s.active() != nil {
		return errors.New("another rollout is running")
	}
	b := p.Bundle
	if !b.From.valid() || !b.To.valid() || b.From == b.To || len(p.Targets) == 0 {
		return errors.New("provide distinct complete version pairs and at least one target")
	}
	if !slices.Equal(b.Order, []string{"firmware", "driver"}) && !slices.Equal(b.Order, []string{"driver", "firmware"}) {
		return errors.New("order must include firmware and driver exactly once")
	}
	seen := map[string]bool{}
	for _, id := range p.Targets {
		d, ok := s.Devices[id]
		if !ok || seen[id] || d.Provider != "sim" || (d.Owner != "host" && d.Owner != "hypervisor") || d.Model != b.Model || d.Current != b.From {
			return fmt.Errorf("unknown, duplicate, incompatible or unauthorised target %q", id)
		}
		seen[id] = true
	}
	s.History = append(s.History, Rollout{ID: len(s.History) + 1, Plan: p, Status: "running", Results: []Result{}})
	return nil
}

func (s *State) Next(id string) *Job {
	r := s.active()
	if r == nil || r.Targets[len(r.Results)] != id {
		return nil
	}
	return &Job{r.ID, s.Devices[id], r.Bundle}
}

func (s *State) Finish(v Result) error {
	// An agent can retry a report after losing the acknowledgement.
	if v.Rollout > 0 && v.Rollout <= len(s.History) {
		for _, old := range s.History[v.Rollout-1].Results {
			if old.ID == v.ID && old.Healthy == v.Healthy && old.Observed == v.Observed && slices.Equal(old.Steps, v.Steps) {
				return nil
			}
		}
	}
	j := s.Next(v.ID)
	if j == nil || j.Rollout != v.Rollout {
		return errors.New("stale or out-of-order report")
	}
	r := s.active()
	r.Results = append(r.Results, v)
	d := j.Device
	d.Current = v.Observed
	s.Devices[v.ID] = d
	if !v.Healthy || v.Observed != r.Bundle.To {
		r.Status = "failed"
	} else if len(r.Results) == len(r.Targets) {
		r.Status = "succeeded"
	}
	return nil
}
