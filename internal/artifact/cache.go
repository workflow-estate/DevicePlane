package artifact

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/workflow-estate/DevicePlane/sdk"
)

type Cache struct {
	Mirror    string // Trusted mTLS endpoint prefix, followed by the artifact digest.
	Dir       string
	Key       ed25519.PublicKey
	Transport http.RoundTripper
}

// Authenticate checks release metadata without downloading the payload.
func (c Cache) Authenticate(b sdk.Bundle) error {
	if err := b.Validate(); err != nil {
		return err
	}
	msg, err := message(b)
	if err != nil || b.Artifacts == nil || len(c.Key) != ed25519.PublicKeySize || !ed25519.Verify(c.Key, msg, b.Signature) {
		return errors.New("missing or invalid release signature")
	}
	return nil
}

// Stage authenticates the manifest before any network access. A configured
// cache requires a signature even if a caller strips the artifact metadata.
func (c Cache) Stage(ctx context.Context, b sdk.Bundle) (sdk.Bundle, error) {
	if err := c.Authenticate(b); err != nil {
		return sdk.Bundle{}, err
	}
	if err := os.MkdirAll(c.Dir, 0700); err != nil {
		return sdk.Bundle{}, err
	}
	info, err := os.Lstat(c.Dir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return sdk.Bundle{}, errors.New("cache must be a private directory (0700)")
	}
	pair := *b.Artifacts
	if b.Module == "" {
		pair.Firmware.Path, err = c.fetch(ctx, pair.Firmware)
		if err != nil {
			return sdk.Bundle{}, fmt.Errorf("firmware: %w", err)
		}
	}
	if b.FirmwareTarget == nil {
		pair.Driver.Path, err = c.fetch(ctx, pair.Driver)
		if err != nil {
			return sdk.Bundle{}, fmt.Errorf("driver: %w", err)
		}
	}
	b.Artifacts = &pair
	return b, nil
}

func checkBytes(src io.Reader, dst io.Writer, a sdk.Artifact) error {
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(h, dst), io.LimitReader(src, a.Size+1))
	if err != nil {
		return err
	}
	if n != a.Size || hex.EncodeToString(h.Sum(nil)) != a.SHA256 {
		return errors.New("size or SHA-256 mismatch")
	}
	return nil
}

func (c Cache) fetch(ctx context.Context, a sdk.Artifact) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	path := filepath.Join(c.Dir, a.SHA256)
	if info, err := os.Lstat(path); err == nil {
		if !info.Mode().IsRegular() {
			return "", errors.New("unexpected cache entry")
		}
		f, err := os.Open(path)
		if err != nil {
			return "", err
		}
		err = checkBytes(f, io.Discard, a)
		f.Close()
		if err == nil {
			return path, ctx.Err()
		}
	} else if !os.IsNotExist(err) {
		return "", err
	}

	target := a.URL
	if c.Mirror != "" {
		target = c.Mirror + a.SHA256
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return "", errors.New("invalid download request")
	}
	req.Header.Set("Accept-Encoding", "identity")
	client := http.Client{Timeout: 15 * time.Minute, Transport: c.Transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return "", errors.New("HTTPS download failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download returned HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength >= 0 && resp.ContentLength != a.Size {
		return "", errors.New("content length mismatch")
	}
	f, err := os.CreateTemp(c.Dir, ".partial-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	err = checkBytes(resp.Body, f, a)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return "", err
	}
	return path, nil
}
