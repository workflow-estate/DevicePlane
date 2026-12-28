// Package plane models a serial rollout. The first target is the canary.
package plane

import (
	"errors"
	"fmt"
	"slices"

	"github.com/workflow-estate/DevicePlane/sdk"
)

type Pair = sdk.Pair
type Device = sdk.Device
type Bundle = sdk.Bundle

type Plan struct {
	Bundle  Bundle   `json:"bundle"`
	Targets []string `json:"targets"`
}

type Job struct {
	Mirrored bool   `json:"mirrored,omitempty"`
	Rollout  int    `json:"rollout"`
	Device   Device `json:"device"`
	Bundle   Bundle `json:"bundle"`
}

type Result struct {
	Rollout  int      `json:"rollout"`
	ID       string   `json:"id"`
	Observed Pair     `json:"observed"`
	Healthy  bool     `json:"healthy"`
	Steps    []string `json:"steps"`
}

type Rollout struct {
	Claimed bool `json:"claimed,omitempty"`
	ID      int  `json:"id"`
	Plan
	Status  string   `json:"status"`
	Results []Result `json:"results"`
}

type State struct {
	Fleet   bool              `json:"driver_fleet,omitempty"`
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
		if !d.Current.Valid() {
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
	if b.FirmwareTarget != nil {
		return errors.New("firmware releases require local dp-agent firmware execution")
	}
	if b.Module != "" && !s.Fleet {
		return errors.New("module releases require local dp-agent driver execution")
	}
	if err := b.Validate(); err != nil {
		return err
	}
	if len(p.Targets) == 0 {
		return errors.New("missing targets")
	}
	seen := map[string]bool{}
	for _, id := range p.Targets {
		d, ok := s.Devices[id]
		if !ok || seen[id] || !compatible(s.Fleet, d, b) || d.Model != b.Model || d.Current != b.From {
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
	return &Job{Rollout: r.ID, Device: s.Devices[id], Bundle: r.Bundle}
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
	r.Claimed = false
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
