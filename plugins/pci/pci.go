package pci

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/workflow-estate/DevicePlane/sdk"
)

type Plugin struct{ Root string }

func (Plugin) Name() string { return "pci" }

// Discover reads Linux sysfs without probing or modifying hardware.
func (p Plugin) Discover(ctx context.Context, node, owner string) ([]sdk.Device, error) {
	root := p.Root
	if node == "" || strings.Contains(node, "/") {
		return nil, errors.New("provide a unique node name without slashes")
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	devices := []sdk.Device{}
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		dir := filepath.Join(root, e.Name())
		read := func(path string) string {
			b, _ := os.ReadFile(filepath.Join(dir, path))
			return strings.TrimSpace(string(b))
		}
		vendor, product := read("vendor"), read("device")
		if vendor == "" || product == "" {
			continue
		}
		d := sdk.Device{ID: node + "/" + e.Name(), Owner: owner, Provider: "pci", Model: vendor + ":" + product}
		if link, err := os.Readlink(filepath.Join(dir, "driver")); err == nil {
			d.Module = filepath.Base(link)
			d.Current.Driver = read("driver/module/version")
		}
		devices = append(devices, d)
	}
	return devices, nil
}
