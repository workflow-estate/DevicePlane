// Package sdk defines DevicePlane's in-process Go plugin contracts.
package sdk

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// Plugin names match Device.Provider exactly. Capabilities are opt-in.
type Plugin interface{ Name() string }

type Discoverer interface {
	Plugin
	Discover(ctx context.Context, node, owner string) ([]Device, error)
}

// Updater opens an isolated session. Open must be read-only and validate
// the device's current identity, versions and supported transition.
type Updater interface {
	Plugin
	Open(context.Context, Device, Bundle) (Session, error)
}

// Session belongs to one job. Calls are serial. Verify returns observed
// versions and an error for unhealthy devices. Rollback restores the source
// pair after a partial or complete apply. Resume requires verified health.
type Session interface {
	Quiesce(context.Context) error
	ApplyFirmware(context.Context) error
	ApplyDriver(context.Context) error
	Activate(context.Context) error
	Verify(context.Context) (Pair, error)
	Rollback(context.Context) error
	Resume(context.Context) error
}

type Registry struct{ plugins map[string]Plugin }

func NewRegistry(plugins ...Plugin) (*Registry, error) {
	r := &Registry{plugins: map[string]Plugin{}}
	for _, p := range plugins {
		if p == nil {
			return nil, errors.New("nil plugin")
		}
		name := p.Name()
		if name == "" || strings.TrimSpace(name) != name || r.plugins[name] != nil {
			return nil, fmt.Errorf("invalid or duplicate plugin %q", name)
		}
		r.plugins[name] = p
	}
	return r, nil
}
func (r *Registry) Discovery(name string) (Discoverer, error) {
	p, ok := r.plugins[name].(Discoverer)
	if !ok {
		return nil, fmt.Errorf("no discovery plugin for %q", name)
	}
	return p, nil
}
func (r *Registry) Updater(name string) (Updater, error) {
	p, ok := r.plugins[name].(Updater)
	if !ok {
		return nil, fmt.Errorf("no update plugin for %q", name)
	}
	return p, nil
}
