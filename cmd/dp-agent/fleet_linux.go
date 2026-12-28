package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/workflow-estate/DevicePlane/internal/artifact"
	"github.com/workflow-estate/DevicePlane/internal/client"
	"github.com/workflow-estate/DevicePlane/internal/plane"
	"github.com/workflow-estate/DevicePlane/plugins/linuxdriver"
	"github.com/workflow-estate/DevicePlane/sdk"
)

// One poll per invocation. Only an explicit maintenance run may claim a job.
func fleetDriver(args []string) error {
	f := flag.NewFlagSet("fleet-driver", flag.ContinueOnError)
	d := plane.Device{Provider: "linux-driver", Owner: "host"}
	f.StringVar(&d.ID, "id", "", "enrolled agent ID")
	f.StringVar(&d.Module, "module", "", "locally approved idle module")
	f.StringVar(&d.Model, "model", "", "locally approved model")
	f.StringVar(&d.Current.Firmware, "firmware", "", "locally asserted unchanged firmware version")
	trust := f.String("trust-key", "", "release public key PEM")
	apply := f.Bool("apply", false, "claim and execute one signed assignment")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 || os.Geteuid() != 0 || d.ID == "" || d.Model == "" || d.Current.Firmware == "" || !sdk.ValidModuleName(d.Module) {
		return errors.New("require root, -id, -model, -module and -firmware")
	}
	key, err := artifact.PublicKey(*trust)
	if err != nil {
		return err
	}
	cache := artifact.Cache{Dir: "/var/lib/deviceplane-fleet-cache", Key: key}
	var j *plane.Job
	if err = client.Fleet("job?id="+url.QueryEscape(d.ID), nil, &j); err != nil {
		return err
	}
	read := func() (string, error) {
		data, e := os.ReadFile(filepath.Join("/sys/module", d.Module, "version"))
		return strings.TrimSpace(string(data)), e
	}
	if j == nil {
		d.Current.Driver, err = read()
		if err != nil {
			return err
		}
		return client.Fleet("devices", d, nil)
	}
	b := j.Bundle
	d.Current.Driver = b.From.Driver
	if j.Device != d || b.Module != d.Module || b.Model != d.Model || b.From != d.Current || j.Rollout < 1 {
		return errors.New("job violates local enrollment")
	}
	if err = cache.Authenticate(b); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	if *apply {
		if err = client.Fleet("claim", plane.Claim{ID: d.ID, Rollout: j.Rollout}, nil); err != nil {
			return err
		}
	}
	status := "blocked"
	staged, execution := cache.Stage(ctx, b)
	if execution == nil {
		report, e := linuxdriver.Run(ctx, staged, *apply)
		status, execution = report.Status, e
	}
	if !*apply {
		fmt.Println(status)
		return execution
	}
	observed, probe := read()
	result := plane.Result{ID: d.ID, Rollout: j.Rollout, Observed: plane.Pair{Firmware: d.Current.Firmware, Driver: observed}, Steps: []string{status}}
	result.Healthy = execution == nil && probe == nil && status == "updated" && result.Observed == b.To
	if !result.Healthy && execution == nil {
		execution = errors.New("post-update verification failed")
	}
	data, _ := json.Marshal(result)
	fmt.Println(string(data))
	for attempt := 0; attempt < 4; attempt++ {
		if attempt > 0 {
			time.Sleep(time.Second << attempt)
		}
		if err = client.Fleet("results", result, nil); err == nil {
			break
		}
	}
	return errors.Join(execution, probe, err)
}
