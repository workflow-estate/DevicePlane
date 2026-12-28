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
	"github.com/workflow-estate/DevicePlane/plugins/linuxdriver"
)

func driver(args []string) error {
	flags := flag.NewFlagSet("driver", flag.ContinueOnError)
	plan := flags.String("plan", "", "signed local driver plan")
	trust := flags.String("trust-key", "", "release public key")
	module := flags.String("module", "", "expected kernel module name")
	model := flags.String("model", "", "expected model")
	cache := flags.String("cache", ".deviceplane-cache", "private cache")
	apply := flags.Bool("apply", false, "replace idle module for this boot")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *plan == "" || *trust == "" || *module == "" || *model == "" {
		return errors.New("require -plan, -trust-key, -module and -model")
	}
	data, err := os.ReadFile(*plan)
	if err != nil {
		return err
	}
	if !json.Valid(data) {
		return errors.New("invalid plan JSON")
	}
	var p plane.Plan
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return err
	}
	if len(p.Targets) != 0 || p.Bundle.Module != *module || p.Bundle.Model != *model {
		return errors.New("expected local plan with matching module and model and no fleet targets")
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
	staged, err := store.Stage(ctx, p.Bundle)
	if err != nil {
		return err
	}
	report, err := linuxdriver.Run(ctx, staged, *apply)
	return errors.Join(err, json.NewEncoder(os.Stdout).Encode(report))
}
