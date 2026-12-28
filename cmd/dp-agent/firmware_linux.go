package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"

	"github.com/workflow-estate/DevicePlane/internal/artifact"
	"github.com/workflow-estate/DevicePlane/internal/plane"
	"github.com/workflow-estate/DevicePlane/plugins/firmware"
)

func firmwareCommand(args []string) error {
	flags := flag.NewFlagSet("firmware", flag.ContinueOnError)
	plan := flags.String("plan", "", "signed firmware plan")
	trust := flags.String("trust-key", "", "release public key")
	device := flags.String("device", "", "exact device identifier")
	op := flags.String("operation", "preflight", "preflight, stage, activate, install or verify")
	cache := flags.String("cache", ".deviceplane-cache", "private cache")
	apply := flags.Bool("apply", false, "authorize this local firmware operation")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *plan == "" || *trust == "" || *device == "" {
		return errors.New("require -plan, -trust-key and -device")
	}
	switch *op {
	case "stage", "activate", "install":
		if !*apply {
			return errors.New("write requires -apply")
		}
	case "verify", "preflight":
		if *apply {
			return errors.New("read-only operation cannot use -apply")
		}
	default:
		return errors.New("unknown operation")
	}
	data, err := os.ReadFile(*plan)
	if err != nil {
		return err
	}
	var p plane.Plan
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if !json.Valid(data) {
		return errors.New("invalid JSON")
	}
	if err := dec.Decode(&p); err != nil {
		return err
	}
	if len(p.Targets) != 0 || p.Bundle.FirmwareTarget == nil || p.Bundle.FirmwareTarget.Device != *device {
		return errors.New("require matching local firmware plan without fleet targets")
	}
	key, err := artifact.PublicKey(*trust)
	if err != nil {
		return err
	}
	ctx := context.Background()
	store := artifact.Cache{Dir: *cache, Key: key}
	if err := authorizeLocal(&store, p.Bundle); err != nil {
		return err
	}
	staged := p.Bundle
	if *op != "verify" && *op != "activate" {
		staged, err = store.Stage(ctx, staged)
	}
	if err != nil {
		return err
	}
	report, err := firmware.Run(ctx, staged, *op)
	return errors.Join(err, json.NewEncoder(os.Stdout).Encode(report))
}
