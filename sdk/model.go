package sdk

import (
	"errors"
	"slices"
	"strings"
)

type Pair struct {
	Firmware string `json:"firmware"`
	Driver   string `json:"driver"`
}

func (p Pair) Valid() bool {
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

func (b Bundle) Validate() error {
	if strings.TrimSpace(b.Model) == "" {
		return errors.New("missing model")
	}
	if !b.From.Valid() || !b.To.Valid() || b.From == b.To {
		return errors.New("provide distinct complete version pairs")
	}
	if !slices.Equal(b.Order, []string{"firmware", "driver"}) && !slices.Equal(b.Order, []string{"driver", "firmware"}) {
		return errors.New("order must include firmware and driver exactly once")
	}
	return nil
}
