package linuxdriver

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/workflow-estate/DevicePlane/sdk"
)

func lookup(name string) (string, error) {
	for _, dir := range []string{"/usr/sbin", "/sbin", "/usr/bin", "/bin"} {
		path := filepath.Join(dir, name)
		if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
			continue
		}
		return path, nil
	}
	return "", fmt.Errorf("missing kmod tool %s", name)
}

func tool(ctx context.Context, name string, args ...string) (string, error) {
	path, err := lookup(name)
	if err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = []string{"LC_ALL=C", "PATH=/usr/sbin:/usr/bin:/sbin:/bin"}
	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return "", fmt.Errorf("%s: %w: %s", name, err, strings.TrimSpace(string(exit.Stderr)))
		}
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// Run requires a previously authenticated and staged driver artifact.
// A local lock serializes apply operations independently of the cache path.
func Run(ctx context.Context, b sdk.Bundle, apply bool) (Report, error) {
	blocked := Report{Module: b.Module, From: b.From.Driver, To: b.To.Driver, Status: "blocked"}
	for _, name := range []string{"modinfo", "insmod", "rmmod"} {
		if _, err := lookup(name); err != nil {
			return blocked, err
		}
	}
	if apply {
		if os.Geteuid() != 0 {
			return blocked, errors.New("apply requires root")
		}
		lock, err := os.OpenFile("/run/deviceplane-driver.lock", os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
		if err != nil {
			return blocked, err
		}
		defer lock.Close()
		if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			return blocked, err
		}
	}
	return (engine{root: "/", run: tool}).execute(ctx, b, apply)
}

// Private copies protect both the rollback image and the verified candidate
// from later replacement at their original paths.
func snapshot(src, dst string, want *sdk.Artifact) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return errors.New("expected nonempty regular module file")
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(out, h), in)
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if want != nil && (n != want.Size || fmt.Sprintf("%x", h.Sum(nil)) != want.SHA256) {
		return errors.New("staged module integrity mismatch")
	}
	return nil
}

func (e engine) execute(ctx context.Context, b sdk.Bundle, apply bool) (Report, error) {
	r := Report{Module: b.Module, From: b.From.Driver, To: b.To.Driver, Status: "blocked"}
	if err := b.Validate(); err != nil {
		return r, err
	}
	if b.Module == "" || b.Artifacts == nil || b.Artifacts.Driver.Path == "" {
		return r, errors.New("require staged module release")
	}
	installed, err := e.run(ctx, "modinfo", "-n", b.Module)
	if err != nil {
		return r, err
	}
	if !filepath.IsAbs(installed) || !strings.HasSuffix(installed, ".ko") {
		return r, errors.New("require installed uncompressed .ko rollback image")
	}
	dir, err := os.MkdirTemp("", "deviceplane-driver-*")
	if err != nil {
		return r, err
	}
	defer os.RemoveAll(dir)
	old, next := filepath.Join(dir, "previous.ko"), filepath.Join(dir, "candidate.ko")
	if err := snapshot(installed, old, nil); err != nil {
		return r, err
	}
	if err := snapshot(b.Artifacts.Driver.Path, next, &b.Artifacts.Driver); err != nil {
		return r, err
	}
	if err := e.inspect(ctx, b, old, next, &r); err != nil {
		return r, err
	}
	disabled, err := read(filepath.Join(e.root, "proc/sys/kernel/modules_disabled"))
	if err != nil || disabled != "0" {
		return r, errors.New("module changes disabled or unknown")
	}
	if !apply {
		r.Status = "ready"
		return r, nil
	}
	if err := ctx.Err(); err != nil {
		return r, err
	}
	if err := e.verify(b.Module, r.From); err != nil {
		return r, err
	}
	if err := e.idle(b.Module); err != nil {
		return r, err
	}
	// Once removal begins, caller cancellation must not skip recovery.
	critical := context.WithoutCancel(ctx)
	if _, err := e.run(critical, "rmmod", b.Module); err != nil {
		return r, err
	}
	_, loadErr := e.run(critical, "insmod", next)
	cause := loadErr
	if cause == nil {
		cause = e.verify(b.Module, r.To)
	}
	if cause == nil {
		r.Status = "updated"
		return r, nil
	}
	r.Status = "recovery-required"
	recovery, stop := context.WithTimeout(critical, 2*time.Minute)
	defer stop()
	if err := e.restore(recovery, r, old, loadErr == nil); err != nil {
		return r, errors.Join(cause, fmt.Errorf("recovery failed: %w", err))
	}
	r.Status = "rolled-back"
	return r, cause
}

func (e engine) restore(ctx context.Context, r Report, old string, loaded bool) error {
	if _, err := os.Stat(e.module(r.Module)); err == nil {
		if !loaded {
			return errors.New("unexpected module present; refusing to unload it")
		}
		if err := e.idle(r.Module); err != nil {
			return err
		}
		if _, err := e.run(ctx, "rmmod", r.Module); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if _, err := e.run(ctx, "insmod", old); err != nil {
		return err
	}
	return e.verify(r.Module, r.From)
}
