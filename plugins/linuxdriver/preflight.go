// Package linuxdriver performs local, runtime-only Linux module transitions.
package linuxdriver

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/workflow-estate/DevicePlane/sdk"
)

type engine struct {
	root string
	run  func(context.Context, string, ...string) (string, error)
}

type Report struct {
	Module       string   `json:"module"`
	Kernel       string   `json:"kernel"`
	From         string   `json:"from"`
	To           string   `json:"to"`
	Dependencies []string `json:"dependencies"`
	Status       string   `json:"status"`
}

func read(path string) (string, error) {
	data, err := os.ReadFile(path)
	return strings.TrimSpace(string(data)), err
}

func (e engine) module(name string) string { return filepath.Join(e.root, "sys/module", name) }

func (e engine) idle(name string) error {
	dir := e.module(name)
	for _, check := range []struct{ field, want string }{{"initstate", "live"}, {"refcnt", "0"}} {
		value, err := read(filepath.Join(dir, check.field))
		if err != nil {
			return err
		}
		if value != check.want {
			return fmt.Errorf("%s: %s is %q, expected %q", name, check.field, value, check.want)
		}
	}
	holders, err := os.ReadDir(filepath.Join(dir, "holders"))
	if err != nil {
		return err
	}
	if len(holders) > 0 {
		return fmt.Errorf("module held by %s", holders[0].Name())
	}
	drivers := filepath.Join(dir, "drivers")
	links, err := os.ReadDir(drivers)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, link := range links {
		entries, err := os.ReadDir(filepath.Join(drivers, link.Name()))
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if entry.Type()&os.ModeSymlink != 0 && entry.Name() != "module" {
				return fmt.Errorf("driver %s has binding %s", link.Name(), entry.Name())
			}
		}
	}
	return nil
}

func (e engine) verify(name, version string) error {
	for _, check := range []struct{ field, want string }{{"initstate", "live"}, {"version", version}} {
		got, err := read(filepath.Join(e.module(name), check.field))
		if err != nil {
			return err
		}
		if got != check.want {
			return fmt.Errorf("%s %s: got %q, expected %q", name, check.field, got, check.want)
		}
	}
	return nil
}

// Resolve the transitive requirements without loading additional modules.
// Missing dependencies and soft dependencies require a separate maintenance plan.
func (e engine) dependencies(ctx context.Context, files []string, r *Report) error {
	seen := map[string]bool{}
	visiting := map[string]bool{r.Module: true}
	var visit func(string) error
	visit = func(file string) error {
		soft, err := e.run(ctx, "modinfo", "-F", "softdep", file)
		if err != nil {
			return err
		}
		if soft != "" {
			return errors.New("soft dependencies unsupported")
		}
		raw, err := e.run(ctx, "modinfo", "-F", "depends", file)
		if err != nil {
			return err
		}
		if raw == "" {
			return nil
		}
		for _, dep := range strings.Split(raw, ",") {
			dep = strings.ReplaceAll(strings.TrimSpace(dep), "-", "_")
			if !sdk.ValidModuleName(dep) {
				return errors.New("invalid dependency name")
			}
			if visiting[dep] {
				return fmt.Errorf("dependency cycle through %s", dep)
			}
			if seen[dep] {
				continue
			}
			state, err := read(filepath.Join(e.module(dep), "initstate"))
			if err != nil || state != "live" {
				return fmt.Errorf("dependency %s is not live", dep)
			}
			visiting[dep] = true
			if err := visit(dep); err != nil {
				return err
			}
			delete(visiting, dep)
			seen[dep] = true
			r.Dependencies = append(r.Dependencies, dep)
		}
		return nil
	}
	for _, file := range files {
		if err := visit(file); err != nil {
			return err
		}
	}
	return nil
}

func (e engine) inspect(ctx context.Context, b sdk.Bundle, old, next string, r *Report) error {
	kernel, err := read(filepath.Join(e.root, "proc/sys/kernel/osrelease"))
	if err != nil || kernel == "" {
		return errors.New("cannot read kernel release")
	}
	r.Kernel = kernel
	if err := e.verify(b.Module, b.From.Driver); err != nil {
		return err
	}
	if err := e.idle(b.Module); err != nil {
		return err
	}
	var magic string
	for _, item := range []struct{ file, version string }{{old, b.From.Driver}, {next, b.To.Driver}} {
		for _, field := range []struct{ name, want string }{{"name", b.Module}, {"version", item.version}} {
			value, err := e.run(ctx, "modinfo", "-F", field.name, item.file)
			if err != nil {
				return err
			}
			if value != field.want {
				return fmt.Errorf("module %s mismatch: %q vs %q", field.name, value, field.want)
			}
		}
		value, err := e.run(ctx, "modinfo", "-F", "vermagic", item.file)
		if err != nil {
			return err
		}
		fields := strings.Fields(value)
		if len(fields) == 0 || fields[0] != kernel || (magic != "" && magic != value) {
			return errors.New("kernel vermagic mismatch")
		}
		magic = value
	}
	src, err := read(filepath.Join(e.module(b.Module), "srcversion"))
	if err == nil {
		disk, err := e.run(ctx, "modinfo", "-F", "srcversion", old)
		if err != nil || disk != src {
			return errors.New("rollback source differs from running module")
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	return e.dependencies(ctx, []string{old, next}, r)
}
