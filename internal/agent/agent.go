package agent

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/workflow-estate/DevicePlane/internal/plane"
)

// PCI reads Linux sysfs without probing or modifying hardware.
func PCI(root, node, owner string) ([]plane.Device, error) {
	if node == "" || strings.Contains(node, "/") {
		return nil, errors.New("provide a unique node name without slashes")
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	devices := []plane.Device{}
	for _, e := range entries {
		dir := filepath.Join(root, e.Name())
		read := func(path string) string {
			b, _ := os.ReadFile(filepath.Join(dir, path))
			return strings.TrimSpace(string(b))
		}
		vendor, product := read("vendor"), read("device")
		if vendor == "" || product == "" {
			continue
		}
		d := plane.Device{ID: node + "/" + e.Name(), Owner: owner, Provider: "pci", Model: vendor + ":" + product}
		if link, err := os.Readlink(filepath.Join(dir, "driver")); err == nil {
			d.Module = filepath.Base(link)
			d.Current.Driver = read("driver/module/version")
		}
		devices = append(devices, d)
	}
	return devices, nil
}

// Simulate uses the controller snapshot as the simulated device's initial state.
// No real device is ever opened. A failed health check restores both versions.
func Simulate(j plane.Job, fail bool) (plane.Result, error) {
	d := j.Device
	if d.Provider != "sim" || (d.Owner != "host" && d.Owner != "hypervisor") || d.Model != j.Bundle.Model || d.Current != j.Bundle.From {
		return plane.Result{}, errors.New("refusing incompatible simulation")
	}
	r := plane.Result{ID: d.ID, Rollout: j.Rollout, Observed: d.Current, Steps: []string{"preflight", "drain"}}
	for _, part := range j.Bundle.Order {
		switch part {
		case "firmware":
			r.Observed.Firmware = j.Bundle.To.Firmware
		case "driver":
			r.Observed.Driver = j.Bundle.To.Driver
		default:
			return plane.Result{}, errors.New("unsupported component")
		}
		r.Steps = append(r.Steps, "apply "+part)
	}
	r.Steps = append(r.Steps, "verify")
	r.Healthy = !fail && r.Observed == j.Bundle.To
	if !r.Healthy {
		r.Observed = d.Current
		r.Steps = append(r.Steps, "rollback", "verify recovery")
	}
	r.Steps = append(r.Steps, "resume")
	return r, nil
}
