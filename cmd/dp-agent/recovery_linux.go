package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"

	"github.com/workflow-estate/DevicePlane/internal/artifact"
	"github.com/workflow-estate/DevicePlane/internal/journal"
	"github.com/workflow-estate/DevicePlane/plugins/firmware"
	"github.com/workflow-estate/DevicePlane/plugins/linuxdriver"
)

func recoveryCommand(action string, args []string) error {
	flags := flag.NewFlagSet(action, flag.ContinueOnError)
	trust := flags.String("trust-key", "", "release public key")
	restore := flags.Bool("restore-driver", false, "restore missing module from verified same-boot backup")
	confirm := flags.Bool("confirm-source", false, "operator confirmed no pending firmware operation")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || (action == "journal" && len(args) != 0) || (action == "recover" && *trust == "") {
		return errors.New("usage: dp-agent journal | recover -trust-key PUBLIC.pem [-restore-driver | -confirm-source]")
	}
	s, err := journal.Open()
	if err != nil {
		return err
	}
	defer s.Close()
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	r := s.Current()
	if action == "journal" || r == nil {
		return enc.Encode(r)
	}
	key, err := artifact.PublicKey(*trust)
	if err != nil {
		return err
	}
	if err := (artifact.Cache{Key: key}).Authenticate(r.Bundle); err != nil {
		return err
	}
	if r.Complete() {
		return enc.Encode(r)
	}
	ctx := s.Context(context.Background())
	var phase string
	if r.Bundle.Module != "" {
		if *confirm {
			return errors.New("confirm-source only applies to firmware")
		}
		phase, err = linuxdriver.Reconcile(ctx, r.Bundle, s, *restore)
	} else {
		if *restore {
			return errors.New("restore-driver only applies to modules")
		}
		phase, err = firmware.Reconcile(ctx, r.Bundle, r.Operation, *confirm)
	}
	if phase != r.Phase() {
		if saveErr := s.Mark(phase); saveErr != nil {
			return errors.Join(err, saveErr)
		}
	}
	return errors.Join(err, enc.Encode(r))
}
