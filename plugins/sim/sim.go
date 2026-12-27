// Package sim models a single device in memory for each update session.
package sim

import (
	"context"
	"errors"

	"github.com/workflow-estate/DevicePlane/sdk"
)

type Plugin struct{ FailHealth bool }

func (Plugin) Name() string { return "sim" }
func (p Plugin) Open(ctx context.Context, d sdk.Device, b sdk.Bundle) (sdk.Session, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := b.Validate(); err != nil {
		return nil, err
	}
	if d.ID == "" || d.Provider != p.Name() || (d.Owner != "host" && d.Owner != "hypervisor") || d.Model == "" || d.Model != b.Model || d.Current != b.From {
		return nil, errors.New("refusing incompatible simulation")
	}
	return &session{source: d.Current, current: d.Current, staged: d.Current, target: b.To, fail: p.FailHealth}, nil
}

type session struct {
	source, current, staged, target sdk.Pair
	fail, paused                    bool
}

func (s *session) Quiesce(ctx context.Context) error { s.paused = true; return ctx.Err() }
func (s *session) ready(ctx context.Context) error {
	if !s.paused {
		return errors.New("device is active")
	}
	return ctx.Err()
}
func (s *session) ApplyFirmware(ctx context.Context) error {
	if err := s.ready(ctx); err != nil {
		return err
	}
	s.staged.Firmware = s.target.Firmware
	return nil
}
func (s *session) ApplyDriver(ctx context.Context) error {
	if err := s.ready(ctx); err != nil {
		return err
	}
	s.staged.Driver = s.target.Driver
	return nil
}
func (s *session) Activate(ctx context.Context) error {
	if err := s.ready(ctx); err != nil {
		return err
	}
	if s.staged != s.target {
		return errors.New("incomplete staging")
	}
	s.current = s.staged
	return nil
}
func (s *session) Verify(ctx context.Context) (sdk.Pair, error) {
	if s.fail && s.current == s.target {
		return s.current, errors.New("simulated health failure")
	}
	return s.current, ctx.Err()
}
func (s *session) Rollback(ctx context.Context) error {
	if err := s.ready(ctx); err != nil {
		return err
	}
	s.staged, s.current = s.source, s.source
	return nil
}
func (s *session) Resume(ctx context.Context) error {
	if err := s.ready(ctx); err != nil {
		return err
	}
	s.paused = false
	return nil
}
