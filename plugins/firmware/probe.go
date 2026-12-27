// Package firmware implements local Linux firmware operations.
package firmware

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/workflow-estate/DevicePlane/sdk"
)

type command func(context.Context, string, ...string) ([]byte, error)
type observation struct {
	model, serial, running, stored string
	pending                        int
	active                         int
	slots                          int
	readOnly, updatable, waiting   bool
}

func (run command) probe(ctx context.Context, t sdk.FirmwareTarget) (observation, error) {
	var o observation
	switch t.Backend {
	case "devlink":
		data, err := run(ctx, "devlink", "-j", "dev", "info", t.Device)
		if err != nil {
			return o, err
		}
		var result struct {
			Info map[string]struct {
				Serial      string `json:"serial_number"`
				BoardSerial string `json:"board.serial_number"`
				Versions    struct{ Fixed, Running, Stored map[string]string }
			}
		}
		if err := json.Unmarshal(data, &result); err != nil {
			return o, err
		}
		dev, ok := result.Info[t.Device]
		if !ok {
			return o, errors.New("devlink device not found")
		}
		o.model = dev.Versions.Fixed["board.id"]
		o.serial = dev.Serial
		if o.serial == "" {
			o.serial = dev.BoardSerial
		}
		o.running = dev.Versions.Running[t.VersionKey]
		o.stored = dev.Versions.Stored[t.VersionKey]
	case "fwupd":
		data, err := run(ctx, "fwupdmgr", "get-devices", "--json")
		if err != nil {
			return o, err
		}
		var result struct {
			Devices []struct {
				DeviceID, Name, Version string
				Flags                   []string
			}
		}
		if err := json.Unmarshal(data, &result); err != nil {
			return o, err
		}
		found := false
		for _, dev := range result.Devices {
			if dev.DeviceID != t.Device {
				continue
			}
			if found {
				return o, errors.New("ambiguous fwupd device ID")
			}
			found = true
			o.model = dev.Name
			o.running = dev.Version
			for _, flag := range dev.Flags {
				switch flag {
				case "needs-reboot", "needs-shutdown", "needs-activation":
					o.waiting = true
				}
				if flag == "updatable" {
					o.updatable = true
				}
			}
		}
		if !found {
			return o, errors.New("fwupd device not found")
		}
	case "nvme":
		// NVMe Identify Controller and Firmware Slot Information log, raw binary.
		id, err := run(ctx, "nvme", "id-ctrl", t.Device, "--raw-binary")
		if err != nil {
			return o, err
		}
		if len(id) != 4096 || id[256]&4 == 0 {
			return o, errors.New("invalid Identify Controller data or firmware commands unsupported")
		}
		field := func(b []byte) string { return strings.Trim(string(b), " \x00") }
		o.serial = field(id[4:24])
		o.model = field(id[24:64])
		o.running = field(id[64:72])
		o.slots = int(id[260]>>1) & 7
		o.readOnly = id[260]&1 != 0
		log, err := run(ctx, "nvme", "fw-log", t.Device, "--raw-binary")
		if err != nil {
			return o, err
		}
		if len(log) != 512 {
			return o, errors.New("invalid firmware slot log")
		}
		o.active = int(log[0] & 7)
		o.pending = int(log[0]>>4) & 7
		if o.active == 0 || o.active > o.slots || t.Slot < 1 || t.Slot > o.slots {
			return o, errors.New("invalid or unavailable firmware slot")
		}
		o.stored = field(log[8*t.Slot : 8*t.Slot+8])
	default:
		return o, fmt.Errorf("unknown backend %q", t.Backend)
	}
	return o, nil
}
