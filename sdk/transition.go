package sdk

import (
	"errors"
	"fmt"
)

// Transition is an operator-approved directed change between running versions.
// A joint reboot is an explicit assertion of atomic activation support.
type Transition struct {
	From       Pair   `json:"from"`
	To         Pair   `json:"to"`
	Activation string `json:"activation"`
}

func (t Transition) Component() string {
	if t.From.Firmware == t.To.Firmware {
		return "driver"
	}
	if t.From.Driver == t.To.Driver {
		return "firmware"
	}
	return "both"
}

func (t Transition) Validate() error {
	if !t.From.Valid() || !t.To.Valid() || t.From == t.To {
		return errors.New("transition needs two distinct complete version pairs")
	}
	switch t.Activation {
	case "live", "device-reset", "host-reboot":
		if t.Component() == "both" {
			return errors.New("simultaneous changes require explicit joint-reboot support")
		}
	case "joint-reboot":
		if t.Component() != "both" {
			return errors.New("joint-reboot requires both components to change")
		}
	default:
		return fmt.Errorf("unknown activation %q", t.Activation)
	}
	return nil
}

// checkOrder applies the supplied policy to a direct simulator rollout.
// Intermediate releases and disruptive operations require a separate host plan.
func (b Bundle) checkOrder() error {
	if b.Transitions == nil {
		return nil
	}
	if b.Module != "" || b.FirmwareTarget != nil {
		return errors.New("transition policy is only supported on simulator rollouts")
	}
	approved := make(map[Transition]bool)
	for _, t := range b.Transitions {
		if err := t.Validate(); err != nil {
			return err
		}
		approved[t] = true
	}
	current := b.From
	for _, part := range b.Order {
		next := current
		if part == "firmware" {
			next.Firmware = b.To.Firmware
		} else {
			next.Driver = b.To.Driver
		}
		if current == next {
			continue
		}
		if !approved[Transition{From: current, To: next, Activation: "live"}] {
			return fmt.Errorf("unapproved live %s transition from %v to %v", part, current, next)
		}
		current = next
	}
	return nil
}
