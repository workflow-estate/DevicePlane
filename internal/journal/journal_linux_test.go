package journal

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/workflow-estate/DevicePlane/sdk"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func release() sdk.Bundle {
	a := sdk.Artifact{URL: "https://example.invalid/driver", SHA256: strings.Repeat("a", 64), Size: 4}
	return sdk.Bundle{Model: "nic", Module: "demo", Order: []string{"driver"}, From: sdk.Pair{Firmware: "1", Driver: "1"}, To: sdk.Pair{Firmware: "1", Driver: "2"}, Artifacts: &sdk.Artifacts{Driver: a}, Signature: make([]byte, 64)}
}
func load(t *testing.T, root, boot string) *Store {
	t.Helper()
	s, err := open(filepath.Join(root, "journal"), boot, filepath.Join(root, "lock"))
	check(t, err)
	return s
}

// Exit without running deferred cleanup between module removal and load.
func TestAgentExit(t *testing.T) {
	if root := os.Getenv("DP_TEST_CRASH_ROOT"); root != "" {
		s := load(t, root, "boot-a")
		path := filepath.Join(root, "module")
		check(t, os.WriteFile(path, []byte("original"), 0600))
		check(t, s.Begin(release(), "driver", path))
		check(t, s.Mark("before:rmmod"))
		check(t, os.Remove(path))
		os.Exit(73)
	}
	root := t.TempDir()
	child := exec.Command(os.Args[0], "-test.run=^TestAgentExit$")
	child.Env = append(os.Environ(), "DP_TEST_CRASH_ROOT="+root)
	var exit *exec.ExitError
	if err := child.Run(); !errors.As(err, &exit) || exit.ExitCode() != 73 {
		t.Fatal(err)
	}
	s := load(t, root, "boot-a")
	if s.Current().Phase() != "before:rmmod" || s.Check(release(), "driver") == nil {
		t.Fatal("lost write barrier")
	}
	path, err := s.Backup()
	check(t, err)
	data, err := os.ReadFile(path)
	check(t, err)
	if string(data) != "original" {
		t.Fatal("lost backup")
	}
	check(t, s.Close())
	s = load(t, root, "boot-b")
	if _, err = s.Backup(); err == nil {
		t.Fatal("restoring across reboot")
	}
	check(t, s.Close())
	s = load(t, root, "boot-a")
	defer s.Close()
	check(t, os.WriteFile(path, []byte("tamper"), 0600))
	if _, err = s.Backup(); err == nil {
		t.Fatal("corrupted backup accepted")
	}
	check(t, s.Mark("source-confirmed"))
	check(t, s.Check(release(), "driver"))
}

func TestFirmwareGate(t *testing.T) {
	root := t.TempDir()
	s := load(t, root, "a")
	b := release()
	b.Module = ""
	b.FirmwareTarget = &sdk.FirmwareTarget{Backend: "nvme", Serial: "demo", Device: "/dev/nvme0", Slot: 2}
	b.Order = []string{"firmware"}
	b.Artifacts.Firmware, b.Artifacts.Driver = b.Artifacts.Driver, sdk.Artifact{}
	b.To = sdk.Pair{Firmware: "2", Driver: "1"}
	check(t, s.Begin(b, "stage", ""))
	check(t, s.Mark("staged"))
	check(t, s.Close())
	s = load(t, root, "a")
	if s.Check(b, "stage") == nil || s.Check(release(), "driver") == nil {
		t.Fatal("accepted conflicting operation")
	}
	other := b
	other.Signature = []byte(strings.Repeat("x", 64))
	if s.Check(other, "activate") == nil {
		t.Fatal("cross-release activation")
	}
	check(t, s.Begin(b, "activate", ""))
	check(t, s.Mark("reset-required"))
	check(t, s.Close())
	s = load(t, root, "b")
	defer s.Close()
	if s.SameBoot() || s.Check(b, "activate") == nil {
		t.Fatal("replay")
	}
	check(t, s.Mark("verified"))
	check(t, s.Check(release(), "driver"))
	if len(s.Current().Events) != 5 {
		t.Fatal("missing events")
	}
}

func TestInheritedLock(t *testing.T) {
	root := t.TempDir()
	s := load(t, root, "a")
	cmd := exec.Command("cat")
	input, err := cmd.StdinPipe()
	check(t, err)
	defer input.Close()
	Inherit(s.Context(context.Background()), cmd)
	check(t, cmd.Start())
	check(t, s.Close())
	if other, err := open(filepath.Join(root, "journal"), "a", filepath.Join(root, "lock")); err == nil {
		other.Close()
		t.Fatal("orphan lost lock")
	}
	check(t, input.Close())
	check(t, cmd.Wait())
	check(t, load(t, root, "a").Close())
}

func TestFailedPersistence(t *testing.T) {
	root := t.TempDir()
	s := load(t, root, "a")
	path := filepath.Join(root, "module")
	check(t, os.WriteFile(path, []byte("old"), 0600))
	check(t, s.Begin(release(), "driver", path))
	check(t, os.Rename(s.dir, s.dir+".off"))
	if s.Mark("before:rmmod") == nil {
		t.Fatal("write succeeded unexpectedly")
	}
	check(t, os.Rename(s.dir+".off", s.dir))
	if s.Mark("updated") == nil {
		t.Fatal("poisoned handle accepted completion")
	}
	check(t, s.Close())
	s = load(t, root, "a")
	if s.Current().Phase() != "intent:driver" {
		t.Fatal("lost prior state")
	}
	check(t, s.Close())
	path = filepath.Join(s.dir, "transaction.json")
	raw, err := os.ReadFile(path)
	check(t, err)
	check(t, os.WriteFile(path, []byte(strings.Replace(string(raw), "intent:driver", "updated", 1)), 0600))
	if bad, err := open(s.dir, "a", filepath.Join(root, "lock")); err == nil {
		bad.Close()
		t.Fatal("corrupt journal accepted")
	}
}
