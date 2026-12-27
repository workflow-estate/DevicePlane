package artifact_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/workflow-estate/DevicePlane/internal/agent"
	"github.com/workflow-estate/DevicePlane/internal/artifact"
	"github.com/workflow-estate/DevicePlane/internal/plane"
	"github.com/workflow-estate/DevicePlane/sdk"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

type fixture struct {
	cache    artifact.Cache
	bundle   sdk.Bundle
	requests *atomic.Int32
	key      string
}

func setup(t *testing.T) fixture {
	t.Helper()
	calls := new(atomic.Int32)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, "/firmware", 302)
		case "/short":
			w.(http.Flusher).Flush()
			fmt.Fprint(w, "a")
		case "/long":
			w.(http.Flusher).Flush()
			fmt.Fprint(w, "excess payload")
		default:
			fmt.Fprint(w, r.URL.Path[1:])
		}
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	must(t, err)
	write := func(kind string, der []byte) string {
		path := filepath.Join(dir, kind)
		must(t, os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der}), 0600))
		return path
	}
	data, err := x509.MarshalPKCS8PrivateKey(priv)
	must(t, err)
	key := write("PRIVATE KEY", data)
	data, err = x509.MarshalPKIXPublicKey(pub)
	must(t, err)
	trusted, err := artifact.PublicKey(write("PUBLIC KEY", data))
	must(t, err)
	a := func(name string) sdk.Artifact {
		return sdk.Artifact{URL: srv.URL + "/" + name, Size: int64(len(name)), SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(name)))}
	}
	b := sdk.Bundle{Model: "nic", From: sdk.Pair{Firmware: "1", Driver: "1"}, To: sdk.Pair{Firmware: "2", Driver: "3"}, Order: []string{"firmware", "driver"}, Artifacts: &sdk.Artifacts{Firmware: a("firmware"), Driver: a("driver")}}
	must(t, artifact.Sign(&b, key))
	return fixture{artifact.Cache{Dir: filepath.Join(dir, "cache"), Key: trusted, Transport: srv.Client().Transport}, b, calls, key}
}

func TestCacheRevalidation(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	b, err := f.cache.Stage(ctx, f.bundle)
	must(t, err)
	if f.bundle.Artifacts.Driver.Path != "" {
		t.Fatal("mutated shared plan")
	}
	raw, err := json.Marshal(b)
	must(t, err)
	if strings.Contains(string(raw), f.cache.Dir) {
		t.Fatal("leaked private path")
	}
	_, err = f.cache.Stage(ctx, f.bundle)
	must(t, err)
	if f.requests.Load() != 2 {
		t.Fatal("cache miss")
	}
	must(t, os.WriteFile(b.Artifacts.Driver.Path, []byte("broken"), 0600))
	_, err = f.cache.Stage(ctx, f.bundle)
	must(t, err)
	data, err := os.ReadFile(b.Artifacts.Driver.Path)
	must(t, err)
	if string(data) != "driver" || f.requests.Load() != 3 {
		t.Fatal("failed cache repair")
	}
	b.To.Driver = "4"
	if _, err = f.cache.Stage(ctx, b); err == nil {
		t.Fatal("accepted modified cached bundle")
	}
}

func TestRejectBeforeNetwork(t *testing.T) {
	f := setup(t)
	for _, modify := range []func(*sdk.Bundle){
		func(b *sdk.Bundle) { b.Model = "x" },
		func(b *sdk.Bundle) { b.Order = []string{"driver", "firmware"} },
		func(b *sdk.Bundle) { b.Artifacts.Driver.URL = "https://example.invalid/test" },
		func(b *sdk.Bundle) { b.Artifacts.Driver.URL = "http://example.invalid/test" },
		func(b *sdk.Bundle) { b.Artifacts.Driver.SHA256 = "../escape" },
		func(b *sdk.Bundle) { b.Artifacts = nil; b.Signature = nil },
	} {
		b := f.bundle
		pair := *b.Artifacts
		b.Artifacts = &pair
		modify(&b)
		if _, err := f.cache.Stage(context.Background(), b); err == nil {
			t.Fatal("accepted invalid manifest")
		}
	}
	if f.requests.Load() != 0 {
		t.Fatal("network used before authentication")
	}
}

func TestBadDownloadStopsCanary(t *testing.T) {
	for _, name := range []string{"redirect", "short", "long", "broken"} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			d := &f.bundle.Artifacts.Driver
			d.URL = strings.TrimSuffix(d.URL, "driver") + name
			must(t, artifact.Sign(&f.bundle, f.key))
			s := plane.State{Devices: map[string]sdk.Device{}}
			for _, id := range []string{"canary", "next"} {
				must(t, s.Register(sdk.Device{ID: id, Model: "nic", Owner: "host", Provider: "sim", Current: f.bundle.From}))
			}
			must(t, s.Start(plane.Plan{Bundle: f.bundle, Targets: []string{"canary", "next"}}))
			reg, err := agent.Builtins("", false)
			must(t, err)
			r, err := agent.ExecuteWithCache(context.Background(), reg, *s.Next("canary"), &f.cache)
			must(t, err)
			must(t, s.Finish(r))
			if r.Healthy || r.Observed != f.bundle.From || slices.Contains(r.Steps, "drain") || s.History[0].Status != "failed" || s.Next("next") != nil {
				t.Fatal(r)
			}
			entries, err := os.ReadDir(f.cache.Dir)
			must(t, err)
			if len(entries) != 1 || entries[0].Name() != f.bundle.Artifacts.Firmware.SHA256 || f.requests.Load() != 2 {
				t.Fatal("unexpected cache or redirect", entries)
			}
		})
	}
}

func TestConcurrentStage(t *testing.T) {
	f := setup(t)
	var wg sync.WaitGroup
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := f.cache.Stage(context.Background(), f.bundle); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	files, err := os.ReadDir(f.cache.Dir)
	must(t, err)
	if len(files) != 2 {
		t.Fatal(files)
	}
}

func TestSignedDriverOnly(t *testing.T) {
	f := setup(t)
	b := f.bundle
	b.Module = "demo"
	b.Order = []string{"driver"}
	b.To.Firmware = b.From.Firmware
	b.Artifacts.Firmware = sdk.Artifact{}
	must(t, artifact.Sign(&b, f.key))
	staged, err := f.cache.Stage(context.Background(), b)
	must(t, err)
	if staged.Artifacts.Driver.Path == "" || staged.Artifacts.Firmware.Path != "" || f.requests.Load() != 1 {
		t.Fatal("incorrect stage")
	}
	var s plane.State
	if s.Start(plane.Plan{Bundle: b, Targets: []string{"a"}}) == nil {
		t.Fatal("local plan accepted by fleet")
	}
	b.Module = "other"
	if _, err := f.cache.Stage(context.Background(), b); err == nil {
		t.Fatal("module substitution accepted")
	}
}

func TestFirmwareManifest(t *testing.T) {
	f := setup(t)
	b := f.bundle
	b.FirmwareTarget = &sdk.FirmwareTarget{Device: "/dev/nvme0", Backend: "nvme", Slot: 2, Serial: "serial"}
	b.Order = []string{"firmware"}
	b.Artifacts.Driver = sdk.Artifact{}
	b.To.Driver = b.From.Driver
	must(t, artifact.Sign(&b, f.key))
	staged, err := f.cache.Stage(context.Background(), b)
	must(t, err)
	if staged.Artifacts.Firmware.Path == "" || staged.Artifacts.Driver.Path != "" || f.requests.Load() != 1 {
		t.Fatal("unexpected firmware stage")
	}
	var s plane.State
	if s.Start(plane.Plan{Bundle: b, Targets: []string{"a"}}) == nil {
		t.Fatal("fleet accepted firmware")
	}
	b.FirmwareTarget.Slot = 3
	if f.cache.Authenticate(b) == nil {
		t.Fatal("slot substitution accepted")
	}
}

func TestSignedTransitionPolicy(t *testing.T) {
	f := setup(t)
	b := f.bundle
	mid := b.From
	mid.Firmware = b.To.Firmware
	b.Transitions = []sdk.Transition{
		{From: b.From, To: mid, Activation: "live"},
		{From: mid, To: b.To, Activation: "live"},
	}
	must(t, artifact.Sign(&b, f.key))
	must(t, f.cache.Authenticate(b))
	b.Transitions = nil
	if f.cache.Authenticate(b) == nil {
		t.Fatal("removing signed policy was accepted")
	}
}
