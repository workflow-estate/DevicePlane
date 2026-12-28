package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/workflow-estate/DevicePlane/internal/artifact"
	"github.com/workflow-estate/DevicePlane/internal/client"
	"github.com/workflow-estate/DevicePlane/internal/journal"
	"github.com/workflow-estate/DevicePlane/internal/plane"
	"github.com/workflow-estate/DevicePlane/internal/repository"
	"github.com/workflow-estate/DevicePlane/plugins/firmware"
	"github.com/workflow-estate/DevicePlane/plugins/linuxdriver"
	"github.com/workflow-estate/DevicePlane/sdk"
)

type enrollment struct {
	ID     string             `json:"id"`
	Module string             `json:"module"`
	Target sdk.FirmwareTarget `json:"firmware_target"`
	Hook   string             `json:"hook"`
}

func (e enrollment) inventory(ctx context.Context) (sdk.Device, error) {
	model, version, err := firmware.Inventory(ctx, e.Target)
	if err != nil {
		return sdk.Device{}, err
	}
	data, err := os.ReadFile(filepath.Join("/sys/module", e.Module, "version"))
	if err != nil {
		return sdk.Device{}, err
	}
	d := sdk.Device{Provider: "linux-lifecycle", Owner: "host", ID: e.ID, Module: e.Module, Model: model, TargetID: plane.TargetID(e.Target), Current: sdk.Pair{Firmware: version, Driver: strings.TrimSpace(string(data))}}
	if !d.Current.Valid() {
		return sdk.Device{}, errors.New("missing hardware version")
	}
	return d, nil
}

// Hooks are provisioned locally. Neither command paths nor arguments come from jobs.
func (e enrollment) hook(ctx context.Context, action string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, e.Hook, action, e.ID)
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C"}
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s: %w", action, err)
	}
	return nil
}

type checkpoint struct {
	Claim   plane.Claim
	Release string
	Boot    string
	Result  *plane.Result
}

func saveCheckpoint(path string, p checkpoint) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".progress-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(p)
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

func deliver(path string, r *plane.Result, send func(string, any, any) error) error {
	if err := send("results", r, nil); err != nil {
		return err
	}
	if err := os.Remove(path); err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(r)
}

func lifecycle(args []string) error {
	f := flag.NewFlagSet("lifecycle", flag.ContinueOnError)
	file := f.String("config", "", "local enrollment JSON")
	trust := f.String("trust-key", "", "public release key")
	apply := f.Bool("apply", false, "authorize one assigned step")
	reboot := f.Bool("reboot", false, "permit the local reboot hook if activation requires it")
	if err := f.Parse(args); err != nil {
		return err
	}
	if os.Geteuid() != 0 || f.NArg() != 0 || (*reboot && !*apply) {
		return errors.New("require root and explicit -apply for reboot")
	}
	var e enrollment
	data, err := os.ReadFile(*file)
	if err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if dec.Decode(&e) != nil || dec.Decode(new(any)) != io.EOF || e.ID == "" || !sdk.ValidModuleName(e.Module) || e.Target.Validate() != nil || !filepath.IsAbs(e.Hook) {
		return errors.New("invalid lifecycle enrollment")
	}
	key, err := artifact.PublicKey(*trust)
	if err != nil {
		return err
	}
	const dir = "/var/lib/deviceplane-lifecycle"
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 || info.Sys().(*syscall.Stat_t).Uid != 0 {
		return errors.New("require root-owned private lifecycle directory")
	}
	lock, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return err
	}
	path := dir + "/progress.json"
	var saved checkpoint
	data, err = os.ReadFile(path)
	if err == nil {
		if json.Unmarshal(data, &saved) != nil || saved.Claim.ID != e.ID || saved.Claim.Step < 1 || saved.Release == "" {
			return errors.New("invalid lifecycle checkpoint")
		}
		if saved.Result != nil {
			return deliver(path, saved.Result, client.Fleet)
		}
	} else if !os.IsNotExist(err) {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Minute)
	defer cancel()
	var j *plane.Job
	poll := func(out **plane.Job) error { return client.Fleet("job?id="+url.QueryEscape(e.ID), nil, out) }
	if err = poll(&j); err != nil {
		return err
	}
	if j == nil {
		if saved.Release != "" {
			return errors.New("reconcile saved checkpoint before enrollment")
		}
		d, err := e.inventory(ctx)
		if err != nil {
			return err
		}
		return client.Fleet("devices", d, nil)
	}
	cache := artifact.Cache{Dir: dir + "/cache", Key: key}
	b := j.Bundle
	if err = cache.Authenticate(b); err != nil {
		return err
	}
	if !j.Mirrored || j.Device.ID != e.ID || j.Device.Module != e.Module || j.Device.TargetID != plane.TargetID(e.Target) || !plane.Matches(j.Device, b) || j.Device.Current != b.From || j.Step < 1 || j.Count < j.Step || j.Rollout < 1 {
		return errors.New("job violates lifecycle enrollment")
	}
	claim := plane.Claim{ID: e.ID, Rollout: j.Rollout, Step: j.Step}
	release := repository.ID(b)
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return err
	}
	if err = checkResume(saved, claim, release, string(boot), j.Claimed); err != nil {
		return err
	}
	if !j.Claimed {
		if err = useMirror(&cache, b); err != nil {
			return err
		}
		b, err = cache.Stage(ctx, b)
		if err != nil {
			return err
		}
		if !*apply {
			d, err := e.inventory(ctx)
			if err != nil {
				return err
			}
			if d != j.Device {
				return errors.New("inventory changed")
			}
			if b.Module != "" {
				_, err = linuxdriver.Run(ctx, b, false)
			} else {
				_, err = firmware.Run(ctx, b, "preflight")
			}
			if err != nil {
				return err
			}
			fmt.Println("ready")
			return nil
		}
		if err = client.Fleet("claim", claim, nil); err != nil {
			return err
		}
	} else if !*apply {
		return errors.New("use -apply to verify after reboot")
	}

	current := checkpoint{Claim: claim, Release: release}
	confirm := func() error {
		var active *plane.Job
		if err := poll(&active); err != nil {
			return err
		}
		if active == nil || !active.Claimed || active.Rollout != j.Rollout || active.Step != j.Step || repository.ID(active.Bundle) != release {
			return errors.New("assignment changed")
		}
		return nil
	}
	run := operation{
		hook: e.hook, probe: e.inventory, confirm: confirm,
		update:    func(ctx context.Context) (bool, error) { return updateHardware(ctx, b, confirm) },
		reconcile: func(ctx context.Context) error { return verifyReboot(ctx, b) },
	}
	result, pending, runErr := run.execute(ctx, *j)
	if pending {
		current.Boot = string(boot)
		if err = saveCheckpoint(path, current); err != nil {
			return err
		}
		if *reboot {
			return e.hook(ctx, "reboot")
		}
		fmt.Println("reboot required; run lifecycle -apply after restart")
		return nil
	}
	current.Result = &result
	if err = saveCheckpoint(path, current); err != nil {
		return errors.Join(runErr, err)
	}
	return errors.Join(runErr, deliver(path, &result, client.Fleet))
}

func checkResume(p checkpoint, c plane.Claim, release, boot string, claimed bool) error {
	if !claimed && p.Release == "" {
		return nil
	}
	if !claimed || p.Claim != c || p.Release != release || p.Boot == "" {
		return errors.New("interrupted claim requires manual reconciliation")
	}
	if p.Boot == boot {
		return errors.New("waiting for a new boot")
	}
	return nil
}

type operation struct {
	hook      func(context.Context, string) error
	probe     func(context.Context) (sdk.Device, error)
	confirm   func() error
	update    func(context.Context) (bool, error)
	reconcile func(context.Context) error
}

func (o operation) execute(ctx context.Context, j plane.Job) (r plane.Result, pending bool, err error) {
	r = plane.Result{ID: j.Device.ID, Rollout: j.Rollout, Step: j.Step}
	defer func() {
		if err != nil {
			r.Steps = append(r.Steps, "quarantined")
			if d, e := o.probe(ctx); e == nil {
				r.Observed = d.Current
			}
		}
	}()
	if err = o.hook(ctx, "drain"); err != nil {
		return
	}
	r.Steps = append(r.Steps, "drained")
	if err = o.confirm(); err != nil {
		return
	}
	if j.Claimed {
		if err = o.reconcile(ctx); err != nil {
			return
		}
	} else {
		var d sdk.Device
		d, err = o.probe(ctx)
		if err != nil {
			return
		}
		if d != j.Device {
			err = errors.New("inventory changed before write")
			return
		}
		pending, err = o.update(ctx)
		if err != nil || pending {
			return
		}
	}
	d, e := o.probe(ctx)
	if e != nil {
		err = e
		return
	}
	r.Observed = d.Current
	want := j.Device
	want.Current = j.Bundle.To
	if d != want {
		err = errors.New("post-update identity or versions differ")
		return
	}
	r.Steps = append(r.Steps, "verified")
	if err = o.hook(ctx, "health"); err != nil {
		return
	}
	if err = o.confirm(); err != nil {
		return
	}
	if j.Step == j.Count {
		if err = o.hook(ctx, "resume"); err != nil {
			return
		}
	}
	r.Steps = append(r.Steps, "healthy")
	r.Healthy = true
	return
}

func updateHardware(ctx context.Context, b sdk.Bundle, confirm func() error) (bool, error) {
	if b.Module != "" {
		if _, err := linuxdriver.Run(ctx, b, false); err != nil {
			return false, err
		}
		if err := confirm(); err != nil {
			return false, err
		}
		r, err := linuxdriver.Run(ctx, b, true)
		if err == nil && r.Status != "updated" {
			err = errors.New("driver did not update")
		}
		return false, err
	}
	if _, err := firmware.Run(ctx, b, "preflight"); err != nil {
		return false, err
	}
	if err := confirm(); err != nil {
		return false, err
	}
	op := "stage"
	if b.FirmwareTarget.Backend == "fwupd" {
		op = "install"
	}
	r, err := firmware.Run(ctx, b, op)
	if err != nil {
		return false, err
	}
	if r.Status == "staged" {
		if err = confirm(); err != nil {
			return false, err
		}
		r, err = firmware.Run(ctx, b, "activate")
		if err != nil {
			return false, err
		}
	}
	switch r.Status {
	case "verified":
		return false, nil
	case "reset-required", "verification-pending":
		return true, nil
	default:
		return false, fmt.Errorf("unexpected firmware state %s", r.Status)
	}
}

func verifyReboot(ctx context.Context, b sdk.Bundle) error {
	if b.FirmwareTarget == nil {
		return errors.New("expected firmware checkpoint")
	}
	s, err := journal.Open()
	if err != nil {
		return err
	}
	defer s.Close()
	r := s.Current()
	if r == nil || s.SameBoot() || repository.ID(r.Bundle) != repository.ID(b) {
		return errors.New("firmware journal mismatch")
	}
	if _, err = firmware.Run(ctx, b, "verify"); err != nil {
		return err
	}
	if r.Phase() == "verified" {
		return nil
	}
	return s.Mark("verified")
}
