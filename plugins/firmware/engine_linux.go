package firmware

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"

	"github.com/workflow-estate/DevicePlane/internal/journal"
	"github.com/workflow-estate/DevicePlane/sdk"
)

type Report struct {
	Device    string `json:"device"`
	Operation string `json:"operation"`
	Running   string `json:"running,omitempty"`
	Stored    string `json:"stored,omitempty"`
	Status    string `json:"status"`
}

func tool(ctx context.Context, name string, args ...string) ([]byte, error) {
	for _, dir := range []string{"/usr/sbin", "/usr/bin", "/sbin", "/bin"} {
		path := filepath.Join(dir, name)
		if _, err := os.Stat(path); err != nil {
			continue
		}
		cmd := exec.CommandContext(ctx, path, args...)
		journal.Inherit(ctx, cmd)
		cmd.Env = []string{"LC_ALL=C", "PATH=/usr/sbin:/usr/bin:/sbin:/bin"}
		out, err := cmd.Output()
		if err != nil {
			var exit *exec.ExitError
			if errors.As(err, &exit) {
				return nil, fmt.Errorf("%s: %w: %s", name, err, exit.Stderr)
			}
			return nil, err
		}
		return out, nil
	}
	return nil, fmt.Errorf("missing tool %s", name)
}

// Run accepts a bundle authenticated by the agent's artifact cache.
// Hardware mutations require local root and serialize with driver changes.
func Run(ctx context.Context, b sdk.Bundle, op string) (Report, error) {
	if op == "preflight" || op == "verify" {
		return command(tool).execute(ctx, b, op, "/lib/firmware")
	}
	store, err := journal.Open()
	if err != nil {
		return Report{Status: "blocked"}, err
	}
	defer store.Close()
	if err := store.Check(b, op); err != nil {
		return Report{Status: "blocked"}, err
	}
	return command(tool).tracked(store.Context(ctx), b, op, "/lib/firmware", store)
}

func (run command) execute(ctx context.Context, b sdk.Bundle, op, fwdir string) (Report, error) {
	return run.tracked(ctx, b, op, fwdir, nil)
}
func (run command) tracked(ctx context.Context, b sdk.Bundle, op, fwdir string, store *journal.Store) (report Report, result error) {
	r := Report{Operation: op, Status: "blocked"}
	if err := b.Validate(); err != nil {
		return r, err
	}
	if b.FirmwareTarget == nil || (op != "verify" && op != "activate" && b.Artifacts.Firmware.Path == "") {
		return r, errors.New("require staged firmware release")
	}
	t := *b.FirmwareTarget
	r.Device = t.Device
	observe := func() (observation, error) {
		o, err := run.probe(ctx, t)
		if err != nil {
			return o, err
		}
		if o.model != b.Model || o.serial != t.Serial || o.running == "" {
			return o, errors.New("device identity mismatch or missing running version")
		}
		r.Running, r.Stored = o.running, o.stored
		return o, nil
	}
	o, err := observe()
	if err != nil {
		return r, err
	}
	target := b.To.Firmware
	if op == "verify" {
		if o.waiting || o.running != target || (t.Backend == "nvme" && (o.active != t.Slot || o.pending != 0)) {
			return r, errors.New("target firmware is not confirmed active")
		}
		r.Status = "verified"
		return r, nil
	}
	if o.running != b.From.Firmware {
		return r, errors.New("unexpected running firmware")
	}
	if t.Backend == "fwupd" {
		if o.waiting || !o.updatable || (op != "install" && op != "preflight") {
			return r, errors.New("require updatable fwupd device and install operation")
		}
	} else {
		if op != "stage" && op != "activate" && op != "preflight" {
			return r, errors.New("expected stage or activate")
		}
		if t.Backend == "nvme" {
			if (op == "stage" || op == "preflight") && o.stored != "" && o.stored != target {
				return r, errors.New("refusing to overwrite occupied NVMe slot")
			}
			if o.active == t.Slot || o.pending != 0 || (t.Slot == 1 && o.readOnly) || b.Artifacts.Firmware.Size%4 != 0 {
				return r, errors.New("active, pending or protected slot, or unaligned image")
			}
		}
		if op == "activate" && o.stored != target {
			return r, errors.New("target is not staged")
		}
		if op == "stage" && o.stored == target {
			return r, errors.New("target already staged")
		}
		if t.Backend == "devlink" && o.stored != "" && o.stored != o.running && o.stored != target {
			return r, errors.New("different firmware pending")
		}
	}
	if op == "preflight" {
		r.Status = "ready"
		return r, nil
	}
	path := ""
	if op != "activate" {
		var cleanup func()
		path, cleanup, err = copyImage(b.Artifacts.Firmware, t.Backend, fwdir)
		if err != nil {
			return r, err
		}
		defer cleanup()
		// Recheck identity and version after copying a potentially large image.
		latest, err := observe()
		if err != nil {
			return r, err
		}
		if latest != o {
			return r, errors.New("device state changed during preparation")
		}
	}
	if err := ctx.Err(); err != nil {
		return r, err
	}
	r.Status = "recovery-required"
	writer := run
	if store != nil {
		if err := store.Begin(b, op, ""); err != nil {
			return r, err
		}
		defer func() {
			if err := store.Mark(report.Status); err != nil {
				report.Status = "recovery-required"
				result = errors.Join(result, err)
			}
		}()
		writer = func(ctx context.Context, name string, args ...string) ([]byte, error) {
			step := args[0]
			if name == "devlink" {
				step = args[1]
			}
			if err := store.Mark("before:" + name + ":" + step); err != nil {
				return nil, err
			}
			return run(ctx, name, args...)
		}
	}
	if err := writer.write(context.WithoutCancel(ctx), t, op, path); err != nil {
		return r, err
	}
	after, err := observe()
	if err != nil {
		return r, err
	}
	if after.running == target && after.waiting {
		r.Status = "verification-pending"
		return r, nil
	}
	if after.running == target && (t.Backend != "nvme" || (after.active == t.Slot && after.pending == 0)) {
		r.Status = "verified"
		return r, nil
	}
	if after.running != b.From.Firmware {
		return r, errors.New("unexpected firmware after write")
	}
	switch {
	case op == "stage" && after.stored == target && after.pending == 0:
		r.Status = "staged"
	case op == "activate" && t.Backend == "nvme" && after.pending == t.Slot && after.stored == target:
		r.Status = "reset-required"
	case op == "install":
		r.Status = "verification-pending"
	default:
		return r, errors.New("firmware transition could not be confirmed")
	}
	return r, nil
}

func (run command) write(ctx context.Context, t sdk.FirmwareTarget, op, path string) error {
	call := func(name string, args ...string) error { _, err := run(ctx, name, args...); return err }
	switch t.Backend {
	case "devlink":
		if op == "stage" {
			return call("devlink", "dev", "flash", t.Device, "file", path)
		}
		return call("devlink", "dev", "reload", t.Device, "action", "fw_activate")
	case "nvme":
		action := "2"
		if op == "stage" {
			if err := call("nvme", "fw-download", t.Device, "--fw="+path); err != nil {
				return err
			}
			action = "0"
		}
		return call("nvme", "fw-commit", t.Device, "--slot="+strconv.Itoa(t.Slot), "--action="+action)
	case "fwupd":
		return call("fwupdmgr", "local-install", path, t.Device, "--no-reboot-check", "--assume-yes")
	}
	return errors.New("unknown firmware provider")
}

func copyImage(a sdk.Artifact, backend, fwdir string) (string, func(), error) {
	src, err := os.Open(a.Path)
	if err != nil {
		return "", nil, err
	}
	defer src.Close()
	dir, pattern := "", "deviceplane-*.bin"
	if backend == "devlink" {
		dir = fwdir
	}
	if backend == "fwupd" {
		pattern = "deviceplane-*.cab"
	}
	f, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return "", nil, err
	}
	cleanup := func() { os.Remove(f.Name()) }
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(h, f), io.LimitReader(src, a.Size+1))
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil || n != a.Size || fmt.Sprintf("%x", h.Sum(nil)) != a.SHA256 {
		cleanup()
		return "", nil, errors.New("firmware copy failed integrity check")
	}
	name := f.Name()
	if backend == "devlink" {
		name = filepath.Base(name)
	}
	return name, cleanup, nil
}

// Reconcile probes the device without replaying any firmware command.
func Reconcile(ctx context.Context, b sdk.Bundle, op string, confirmSource bool) (string, error) {
	return command(tool).reconcile(ctx, b, op, confirmSource)
}
func (run command) reconcile(ctx context.Context, b sdk.Bundle, op string, confirmSource bool) (string, error) {
	t := *b.FirmwareTarget
	o, err := run.probe(ctx, t)
	if err != nil {
		return "recovery-required", err
	}
	if o.model != b.Model || o.serial != t.Serial {
		return "recovery-required", errors.New("firmware device identity changed")
	}
	if o.running != b.From.Firmware && o.running != b.To.Firmware {
		return "recovery-required", errors.New("unrecognized running firmware")
	}
	if o.waiting {
		return "verification-pending", nil
	}
	if o.running == b.To.Firmware {
		if t.Backend == "nvme" && (o.active != t.Slot || o.pending != 0) {
			return "recovery-required", errors.New("NVMe active or pending slot mismatch")
		}
		return "verified", nil
	}
	if o.pending != 0 {
		if t.Backend == "nvme" && o.pending == t.Slot && o.stored == b.To.Firmware {
			return "reset-required", nil
		}
		return "recovery-required", errors.New("unexpected pending slot")
	}
	if o.stored == b.To.Firmware && op == "stage" && (t.Backend != "nvme" || t.Slot != o.active) {
		return "staged", nil
	}
	if confirmSource && (o.stored == "" || o.stored == o.running) {
		return "source-confirmed", nil
	}
	return "recovery-required", errors.New("source still running; inspect vendor status before retry")
}

// Inventory reads identity and running firmware without issuing a write.
func Inventory(ctx context.Context, t sdk.FirmwareTarget) (string, string, error) {
	if err := t.Validate(); err != nil {
		return "", "", err
	}
	o, err := command(tool).probe(ctx, t)
	if err != nil {
		return "", "", err
	}
	if o.model == "" || o.running == "" || o.serial != t.Serial || o.pending != 0 || o.waiting {
		return "", "", errors.New("device identity mismatch or firmware activation pending")
	}
	return o.model, o.running, nil
}
