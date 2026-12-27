//go:build !linux

package main

import "errors"

func driver([]string) error { return errors.New("driver updates require Linux") }
