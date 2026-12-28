//go:build !linux

package main

import "errors"

func driver([]string) error { return errors.New("driver updates require Linux") }

func firmwareCommand([]string) error         { return errors.New("firmware updates require Linux") }
func recoveryCommand(string, []string) error { return errors.New("hardware recovery requires Linux") }
func fleetDriver([]string) error             { return errors.New("fleet driver updates require Linux") }
func lifecycle([]string) error               { return errors.New("lifecycle requires Linux") }
