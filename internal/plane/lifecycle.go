package plane

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"

	"github.com/workflow-estate/DevicePlane/internal/repository"
	"github.com/workflow-estate/DevicePlane/planner"
	"github.com/workflow-estate/DevicePlane/sdk"
)

// TargetID binds an enrollment to the local backend, address, serial and slot.
func TargetID(t sdk.FirmwareTarget) string {
	data, _ := json.Marshal(t)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func Matches(d Device, b Bundle) bool {
	if d.Provider != "linux-lifecycle" || d.Owner != "host" || b.Model != d.Model {
		return false
	}
	if b.FirmwareTarget != nil {
		return TargetID(*b.FirmwareTarget) == d.TargetID
	}
	return b.Module != "" && b.Module == d.Module
}

type Goal struct {
	Targets []string `json:"targets"`
	To      Pair     `json:"to"`
}

// Prepare selects a path through exact signed version pairs for each host.
func Prepare(g Goal, state State, catalog map[string]repository.Entry) (Plan, error) {
	p := Plan{Targets: g.Targets, Sequences: map[string][]Bundle{}}
	if !g.To.Valid() || len(g.Targets) == 0 {
		return Plan{}, errors.New("missing targets or destination")
	}
	ids := make([]string, 0, len(catalog))
	for id := range catalog {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range g.Targets {
		d := state.Devices[id]
		req := planner.Device{ID: id, Model: d.Model, From: d.Current, To: g.To}
		candidates := map[sdk.Transition][]Bundle{}
		for _, key := range ids {
			e := catalog[key]
			b := e.Bundle
			if !e.Approved() || !Matches(d, b) {
				continue
			}
			// A runtime-only driver would be lost on the next host reboot.
			if b.Module != "" && b.To != g.To {
				continue
			}
			activation := "live"
			if b.FirmwareTarget != nil {
				activation = "host-reboot"
				if b.FirmwareTarget.Backend == "devlink" {
					activation = "device-reset"
				}
			}
			t := sdk.Transition{From: b.From, To: b.To, Activation: activation}
			candidates[t] = append(candidates[t], b)
			req.Transitions = append(req.Transitions, t)
		}
		path, err := planner.Route(req)
		if err != nil || len(path) == 0 {
			return Plan{}, fmt.Errorf("%s: no approved update path", id)
		}
		for _, t := range path {
			if len(candidates[t]) != 1 {
				return Plan{}, fmt.Errorf("%s: ambiguous release for %v", id, t)
			}
			p.Sequences[id] = append(p.Sequences[id], candidates[t][0])
		}
	}
	if err := state.validateSequences(p); err != nil {
		return Plan{}, err
	}
	return p, nil
}

func (s *State) validateSequences(p Plan) error {
	if !s.Fleet || len(p.Targets) == 0 || len(p.Sequences) != len(p.Targets) || !reflect.DeepEqual(p.Bundle, Bundle{}) {
		return errors.New("expected one sequence per fleet target and no standalone bundle")
	}
	seen := map[string]bool{}
	for _, id := range p.Targets {
		d := s.Devices[id]
		seq := p.Sequences[id]
		if seen[id] || len(seq) == 0 || s.Quarantine[id] != 0 {
			return fmt.Errorf("duplicate, quarantined or missing target %q", id)
		}
		seen[id] = true
		current := d.Current
		visited := map[Pair]bool{current: true}
		for i, b := range seq {
			if (b.Module != "" && i != len(seq)-1) || !Matches(d, b) || b.From != current || b.Validate() != nil || visited[b.To] {
				return fmt.Errorf("%s: incompatible release at step %d", id, i+1)
			}
			current = b.To
			visited[current] = true
		}
	}
	return nil
}

func (p Plan) every(ok func(Bundle) bool) bool {
	if p.Sequences == nil {
		return ok(p.Bundle)
	}
	for _, seq := range p.Sequences {
		for _, b := range seq {
			if !ok(b) {
				return false
			}
		}
	}
	return true
}

// Maintenance requires the operator to name the exact rollout and device.
type Maintenance struct {
	Action  string `json:"action"`
	ID      string `json:"id"`
	Rollout int    `json:"rollout"`
	Step    int    `json:"step,omitempty"`
}

func (s *State) maintenance(a Maintenance) error {
	if a.Rollout < 1 || a.Rollout > len(s.History) {
		return errors.New("unknown rollout")
	}
	switch a.Action {
	case "clear-quarantine":
		if s.active() != nil || s.Quarantine[a.ID] != a.Rollout || !s.Devices[a.ID].Current.Valid() {
			return errors.New("require idle fleet, matching quarantine and valid inventory")
		}
		delete(s.Quarantine, a.ID)
		return nil
	case "stop":
		j := s.Next(a.ID)
		if j == nil || j.Rollout != a.Rollout || j.Step != a.Step || j.Step == 0 || j.Claimed {
			return errors.New("only the current unclaimed lifecycle step can be stopped")
		}
		return s.Finish(Result{ID: a.ID, Rollout: a.Rollout, Step: a.Step, Observed: j.Device.Current, Steps: []string{"operator-stop"}})
	default:
		return errors.New("unknown maintenance action")
	}
}
