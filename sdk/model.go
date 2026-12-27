package sdk

import (
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

type Pair struct {
	Firmware string `json:"firmware"`
	Driver   string `json:"driver"`
}

func (p Pair) Valid() bool {
	return strings.TrimSpace(p.Firmware) != "" && strings.TrimSpace(p.Driver) != ""
}

type Device struct {
	ID       string `json:"id"`
	Model    string `json:"model"`
	Owner    string `json:"owner"`
	Provider string `json:"provider"`
	Current  Pair   `json:"current"`
	Module   string `json:"module,omitempty"`
}

type Artifact struct {
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
	// Path is set only by the agent after local verification.
	Path string `json:"-"`
}

type Artifacts struct {
	Firmware Artifact `json:"firmware"`
	Driver   Artifact `json:"driver"`
}

var moduleName = regexp.MustCompile(`^[A-Za-z0-9_]{1,55}$`)

// ValidModuleName accepts canonical Linux module names (underscores, not aliases).
func ValidModuleName(name string) bool { return moduleName.MatchString(name) }

type Bundle struct {
	Module    string     `json:"module,omitempty"`
	Artifacts *Artifacts `json:"artifacts,omitempty"`
	Signature []byte     `json:"signature,omitempty"`
	Model     string     `json:"model"`
	From      Pair       `json:"from"`
	To        Pair       `json:"to"`
	Order     []string   `json:"order"`
}

func (b Bundle) Validate() error {
	if b.Module != "" {
		if !ValidModuleName(b.Module) || !slices.Equal(b.Order, []string{"driver"}) || b.From.Firmware != b.To.Firmware || b.Artifacts == nil || b.Artifacts.Firmware != (Artifact{}) {
			return errors.New("module releases require a driver-only signed transition and unchanged firmware")
		}
	}
	if b.Artifacts != nil || len(b.Signature) > 0 {
		if b.Artifacts == nil || len(b.Signature) != ed25519.SignatureSize {
			return errors.New("signed artifacts required")
		}
		if b.Module == "" {
			if err := b.Artifacts.Firmware.Validate(); err != nil {
				return fmt.Errorf("firmware: %w", err)
			}
		}
		if err := b.Artifacts.Driver.Validate(); err != nil {
			return fmt.Errorf("driver: %w", err)
		}
	}
	if strings.TrimSpace(b.Model) == "" {
		return errors.New("missing model")
	}
	if !b.From.Valid() || !b.To.Valid() || b.From == b.To {
		return errors.New("provide distinct complete version pairs")
	}
	if b.Module == "" && !slices.Equal(b.Order, []string{"firmware", "driver"}) && !slices.Equal(b.Order, []string{"driver", "firmware"}) {
		return errors.New("order must include firmware and driver exactly once")
	}
	return nil
}

func (a Artifact) Validate() error {
	u, err := url.Parse(a.URL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return errors.New("expected HTTPS URL without credentials or fragment")
	}
	if a.Size <= 0 || a.Size > 8<<30 {
		return errors.New("invalid size (maximum 8 GiB)")
	}
	digest, err := hex.DecodeString(a.SHA256)
	if err != nil || len(digest) != 32 || a.SHA256 != strings.ToLower(a.SHA256) {
		return errors.New("expected lowercase SHA-256 hex")
	}
	return nil
}
