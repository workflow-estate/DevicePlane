package linuxdriver

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/workflow-estate/DevicePlane/sdk"
)

type host struct {
	engine
	b     sdk.Bundle
	calls []string
	fault string
	t     *testing.T
}

func (h *host) write(name, data string) {
	h.t.Helper()
	path := filepath.Join(h.root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		h.t.Fatal(err)
	}
}
func (h *host) load(version string) {
	for name, value := range map[string]string{"initstate": "live", "version": version, "refcnt": "0"} {
		h.write("sys/module/demo/"+name, value)
	}
	if err := os.MkdirAll(filepath.Join(h.module("demo"), "holders"), 0700); err != nil {
		h.t.Fatal(err)
	}
}
func fixture(t *testing.T) *host {
	h := &host{engine: engine{root: t.TempDir()}, t: t}
	h.run = h.command
	h.load("1")
	h.write("proc/sys/kernel/osrelease", "6.test")
	h.write("proc/sys/kernel/modules_disabled", "0")
	h.write("sys/module/net_lib/initstate", "live")
	h.write("sys/module/core/initstate", "live")
	h.write("installed.ko", "old")
	h.write("download", "new")
	a := sdk.Artifact{Path: filepath.Join(h.root, "download"), URL: "https://example.invalid/demo.ko", Size: 3, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte("new")))}
	h.b = sdk.Bundle{Model: "demo", Module: "demo", Order: []string{"driver"}, From: sdk.Pair{Firmware: "1", Driver: "1"}, To: sdk.Pair{Firmware: "1", Driver: "2"}, Signature: make([]byte, 64), Artifacts: &sdk.Artifacts{Driver: a}}
	return h
}
func (h *host) command(_ context.Context, name string, args ...string) (string, error) {
	fail := errors.New("fixture failure")
	switch name {
	case "modinfo":
		if args[0] == "-n" {
			return filepath.Join(h.root, "installed.ko"), nil
		}
		file := filepath.Base(args[2])
		switch args[1] {
		case "name":
			return "demo", nil
		case "version":
			if file == "previous.ko" {
				return "1", nil
			}
			return "2", nil
		case "vermagic":
			if h.fault == "abi" && file == "candidate.ko" {
				return "6.test OTHER", nil
			}
			return "6.test SMP", nil
		case "softdep":
			return "", nil
		case "depends":
			if file == "net_lib" {
				return "core", nil
			}
			if file == "core" {
				if h.fault == "cycle" {
					return "demo", nil
				}
				return "", nil
			}
			return "net-lib", nil
		}
	case "rmmod":
		h.calls = append(h.calls, "remove")
		if h.fault == "remove" {
			return "", fail
		}
		if args[0] != "demo" {
			h.t.Fatal(args)
		}
		return "", os.RemoveAll(h.module("demo"))
	case "insmod":
		data, err := read(args[0])
		if err != nil {
			h.t.Fatal(err)
		}
		h.calls = append(h.calls, data)
		switch data {
		case "new":
			switch h.fault {
			case "load", "restore":
				return "", fail
			case "verify", "busy":
				h.load("wrong")
				if h.fault == "busy" {
					h.write("sys/module/demo/refcnt", "1")
				}
			default:
				h.load("2")
			}
		case "old":
			if h.fault == "restore" {
				return "", fail
			}
			h.load("1")
		default:
			h.t.Fatal(data)
		}
		return "", nil
	}
	h.t.Fatal(name, args)
	return "", fail
}

func TestTransition(t *testing.T) {
	for _, tt := range []struct{ fault, status, calls string }{
		{"", "updated", "remove new"},
		{"remove", "blocked", "remove"},
		{"load", "rolled-back", "remove new old"},
		{"verify", "rolled-back", "remove new remove old"},
		{"busy", "recovery-required", "remove new"},
		{"restore", "recovery-required", "remove new old"},
	} {
		t.Run(tt.status+tt.fault, func(t *testing.T) {
			h := fixture(t)
			h.fault = tt.fault
			r, err := h.execute(context.Background(), h.b, true)
			if (err == nil) != (tt.fault == "") || r.Status != tt.status || strings.Join(h.calls, " ") != tt.calls {
				t.Fatal(r, err, h.calls)
			}
			if r.Status == "rolled-back" && h.verify("demo", "1") != nil {
				t.Fatal("failed to restore")
			}
		})
	}
}

func TestPreflightOnly(t *testing.T) {
	h := fixture(t)
	r, err := h.execute(context.Background(), h.b, false)
	if err != nil || r.Status != "ready" || !slices.Equal(r.Dependencies, []string{"core", "net_lib"}) || len(h.calls) > 0 {
		t.Fatal(r, err, h.calls)
	}
}

func TestRejectBeforeRemoval(t *testing.T) {
	for _, fault := range []string{"abi", "cycle", "holder", "ref", "bound", "missing", "tampered", "disabled", "firmware", "wrong-version", "path", "cancel"} {
		t.Run(fault, func(t *testing.T) {
			h := fixture(t)
			h.fault = fault
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			switch fault {
			case "holder":
				h.write("sys/module/demo/holders/client", "")
			case "ref":
				h.write("sys/module/demo/refcnt", "1")
			case "bound":
				h.write("sys/module/demo/drivers/pci:demo/bind", "")
				if err := os.Symlink("/devices/0000", filepath.Join(h.module("demo"), "drivers/pci:demo/0000")); err != nil {
					t.Fatal(err)
				}
			case "missing":
				h.write("sys/module/core/initstate", "going")
			case "tampered":
				h.write("download", "bad")
			case "disabled":
				h.write("proc/sys/kernel/modules_disabled", "1")
			case "firmware":
				h.b.To.Firmware = "2"
			case "wrong-version":
				h.b.To.Driver = "3"
			case "path":
				h.b.Module = "../bad"
			case "cancel":
				cancel()
			}
			r, err := h.execute(ctx, h.b, true)
			if err == nil || r.Status != "blocked" || len(h.calls) != 0 {
				t.Fatal(r, err, h.calls)
			}
		})
	}
}

func TestCrashReconciliation(t *testing.T) {
	h := fixture(t)
	path := filepath.Join(h.root, "previous.ko")
	h.write("previous.ko", "old")
	marked := false
	reconcile := func(restore bool) (string, error) {
		return h.reconcile(context.Background(), h.b, restore, func() (string, error) { return path, nil }, func(phase string) error { marked = phase == "before:restore-driver"; return nil })
	}
	if phase, err := reconcile(false); phase != "source-confirmed" || err != nil {
		t.Fatal(phase, err)
	}
	h.load("2")
	if phase, err := reconcile(true); phase != "updated" || err != nil {
		t.Fatal(phase, err)
	}
	h.load("other")
	if _, err := reconcile(true); err == nil {
		t.Fatal("unknown version")
	}
	if err := os.RemoveAll(h.module("demo")); err != nil {
		t.Fatal(err)
	}
	if _, err := reconcile(false); err == nil || len(h.calls) != 0 {
		t.Fatal("unrequested restore")
	}
	if phase, err := reconcile(true); phase != "rolled-back" || err != nil || !marked || strings.Join(h.calls, " ") != "old" {
		t.Fatal(phase, err, h.calls)
	}
}
