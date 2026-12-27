package firmware

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/workflow-estate/DevicePlane/sdk"
)

type fixture struct {
	t                     *testing.T
	b                     sdk.Bundle
	dir, running, stored  string
	active, pending, frmw byte
	writes                []string
	fail, waiting         bool
}

func setup(t *testing.T, backend string) *fixture {
	f := &fixture{t: t, dir: t.TempDir(), running: "1", active: 1, frmw: 6}
	path := filepath.Join(f.dir, "firmware")
	if err := os.WriteFile(path, []byte("data"), 0600); err != nil {
		t.Fatal(err)
	}
	target := &sdk.FirmwareTarget{Backend: backend, Serial: "serial"}
	switch backend {
	case "nvme":
		target.Device = "/dev/nvme0"
		target.Slot = 2
	case "devlink":
		target.Device = "pci/0000:01:00.0"
		target.VersionKey = "fw"
	case "fwupd":
		target.Device = strings.Repeat("a", 40)
		target.Serial = ""
	}
	a := sdk.Artifact{URL: "https://example.invalid/fw", Size: 4, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte("data"))), Path: path}
	f.b = sdk.Bundle{Model: "nic", FirmwareTarget: target, Order: []string{"firmware"}, Signature: make([]byte, 64), Artifacts: &sdk.Artifacts{Firmware: a}, From: sdk.Pair{Firmware: "1", Driver: "x"}, To: sdk.Pair{Firmware: "2", Driver: "x"}}
	return f
}
func (f *fixture) image(path string) {
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "data" {
		f.t.Fatal(path, err)
	}
}
func (f *fixture) run(_ context.Context, name string, args ...string) ([]byte, error) {
	line := name + " " + strings.Join(args, " ")
	target := f.b.FirmwareTarget
	switch line {
	case "nvme id-ctrl /dev/nvme0 --raw-binary":
		data := make([]byte, 4096)
		copy(data[4:], "serial")
		copy(data[24:], "nic")
		copy(data[64:], f.running)
		data[256] = 4
		data[260] = f.frmw
		return data, nil
	case "nvme fw-log /dev/nvme0 --raw-binary":
		data := make([]byte, 512)
		data[0] = f.active | f.pending<<4
		copy(data[target.Slot*8:], f.stored)
		return data, nil
	case "devlink -j dev info pci/0000:01:00.0":
		return []byte(fmt.Sprintf(`{"info":{"pci/0000:01:00.0":{"serial_number":"serial","versions":{"fixed":{"board.id":"nic"},"running":{"fw":%q},"stored":{"fw":%q}}}}}`, f.running, f.stored)), nil
	case "fwupdmgr get-devices --json":
		flags := `"updatable"`
		if f.waiting {
			flags += `,"needs-reboot"`
		}
		return []byte(fmt.Sprintf(`{"Devices":[{"DeviceId":%q,"Name":"nic","Version":%q,"Flags":[%s]}]}`, target.Device, f.running, flags)), nil
	}
	f.writes = append(f.writes, line)
	if f.fail {
		return nil, errors.New("write failed")
	}
	switch {
	case strings.HasPrefix(line, "nvme fw-download /dev/nvme0 --fw="):
		f.image(strings.TrimPrefix(args[2], "--fw="))
	case line == "nvme fw-commit /dev/nvme0 --slot=2 --action=0":
		f.stored = "2"
	case line == "nvme fw-commit /dev/nvme0 --slot=2 --action=2":
		f.pending = 2
	case strings.HasPrefix(line, "devlink dev flash pci/0000:01:00.0 file deviceplane-"):
		f.image(filepath.Join(f.dir, args[4]))
		f.stored = "2"
	case line == "devlink dev reload pci/0000:01:00.0 action fw_activate":
		f.running = "2"
	case name == "fwupdmgr" && args[0] == "local-install" && args[2] == target.Device && args[3] == "--no-reboot-check":
		f.image(args[1])
		f.running = "2"
		f.waiting = true
	default:
		f.t.Fatal("unexpected command", line)
	}
	return nil, nil
}
func (f *fixture) expect(op, status string, success bool) {
	f.t.Helper()
	r, err := command(f.run).execute(context.Background(), f.b, op, f.dir)
	if r.Status != status || (err == nil) != success {
		f.t.Fatal(op, r, err, f.writes)
	}
}
func TestNVMeLifecycle(t *testing.T) {
	f := setup(t, "nvme")
	f.expect("preflight", "ready", true)
	f.expect("activate", "blocked", false)
	if len(f.writes) != 0 {
		t.Fatal(f.writes)
	}
	f.expect("stage", "staged", true)
	f.b.Artifacts.Firmware.Path = ""
	f.expect("activate", "reset-required", true)
	f.expect("verify", "blocked", false)
	f.active = 2
	f.pending = 0
	f.running = "2"
	f.expect("verify", "verified", true)
	if len(f.writes) != 3 {
		t.Fatal(f.writes)
	}
}
func TestDevlinkLifecycle(t *testing.T) {
	f := setup(t, "devlink")
	f.expect("stage", "staged", true)
	files, _ := os.ReadDir(f.dir)
	if len(files) != 1 {
		t.Fatal("temporary image leaked")
	}
	f.expect("activate", "verified", true)
	f.expect("verify", "verified", true)
}
func TestFwupdLifecycle(t *testing.T) {
	f := setup(t, "fwupd")
	f.expect("stage", "blocked", false)
	f.expect("install", "verification-pending", true)
	f.expect("verify", "blocked", false)
	f.waiting = false
	f.expect("verify", "verified", true)
	if len(f.writes) != 1 {
		t.Fatal(f.writes)
	}
}
func TestGuards(t *testing.T) {
	for _, fault := range []string{"serial", "model", "active", "pending", "protected", "occupied", "slot", "device", "corrupt", "version", "driver"} {
		t.Run(fault, func(t *testing.T) {
			f := setup(t, "nvme")
			target := f.b.FirmwareTarget
			switch fault {
			case "serial":
				target.Serial = "wrong"
			case "model":
				f.b.Model = "wrong"
			case "active":
				f.active = 2
			case "pending":
				f.pending = 3
			case "protected":
				f.active = 2
				f.frmw = 7
				target.Slot = 1
			case "occupied":
				f.stored = "other"
			case "slot":
				target.Slot = 5
			case "device":
				target.Device = "/dev/nvme0n1"
			case "corrupt":
				f.b.Artifacts.Firmware.SHA256 = strings.Repeat("0", 64)
			case "version":
				f.running = "3"
			case "driver":
				f.b.To.Driver = "other"
			}
			f.expect("stage", "blocked", false)
			if len(f.writes) != 0 {
				t.Fatal(f.writes)
			}
		})
	}
}
func TestFailedDownloadStopsCommit(t *testing.T) {
	f := setup(t, "nvme")
	f.fail = true
	f.expect("stage", "recovery-required", false)
	if len(f.writes) != 1 {
		t.Fatal(f.writes)
	}
}

func TestReconcileWithoutWrites(t *testing.T) {
	f := setup(t, "nvme")
	expect := func(op, want string, confirm bool) {
		t.Helper()
		got, err := command(f.run).reconcile(context.Background(), f.b, op, confirm)
		if got != want || (err != nil) != (want == "recovery-required") || len(f.writes) != 0 {
			t.Fatal(got, err, f.writes)
		}
	}
	expect("stage", "recovery-required", false)
	expect("stage", "source-confirmed", true)
	f.stored = "2"
	expect("stage", "staged", false)
	expect("activate", "recovery-required", false)
	f.pending = 2
	expect("activate", "reset-required", false)
	f.active = 2
	f.pending = 0
	f.running = "2"
	expect("activate", "verified", false)
	f.b.FirmwareTarget.Serial = "different"
	expect("activate", "recovery-required", true)
}
