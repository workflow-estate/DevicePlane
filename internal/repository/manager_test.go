package repository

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
	"sync/atomic"
	"testing"

	"github.com/workflow-estate/DevicePlane/internal/artifact"
	"github.com/workflow-estate/DevicePlane/sdk"
)

func TestSync(t *testing.T) {
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	must(err)
	der, err := x509.MarshalPKCS8PrivateKey(key)
	must(err)
	signer := filepath.Join(dir, "key")
	must(os.WriteFile(signer, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0600))
	token := filepath.Join(dir, "token")
	must(os.WriteFile(token, []byte("secret\n"), 0600))
	var calls atomic.Int32
	var index atomic.Value
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret" {
			t.Error("missing token")
			w.WriteHeader(401)
			return
		}
		if r.URL.Path == "/index" {
			json.NewEncoder(w).Encode(index.Load())
			return
		}
		calls.Add(1)
		fmt.Fprint(w, "x")
	}))
	defer srv.Close()
	src := Source{srv.URL + "/index", token}
	cfg := Config{filepath.Join(dir, "repo"), []Source{src}, 60}
	m, err := Open(cfg, pub)
	must(err)
	m.cache.Transport = srv.Client().Transport
	a := sdk.Artifact{URL: srv.URL + "/payload", SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte("x"))), Size: 1}
	b := sdk.Bundle{Module: "dp_fixture", Model: "fixture", From: sdk.Pair{Firmware: "1", Driver: "1"}, To: sdk.Pair{Firmware: "1", Driver: "2"}, Order: []string{"driver"}, Artifacts: &sdk.Artifacts{Driver: a}}
	syncIndex := func() error { index.Store([]sdk.Bundle{b}); return m.syncSource(context.Background(), src) }
	if syncIndex() == nil || calls.Load() != 0 {
		t.Fatal("unsigned download")
	}
	b.Artifacts.Driver.URL = "https://other.invalid/object"
	must(artifact.Sign(&b, signer))
	if syncIndex() == nil {
		t.Fatal("cross-origin download")
	}
	b.Artifacts.Driver = a
	b.Artifacts.Driver.SHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte("y")))
	must(artifact.Sign(&b, signer))
	if syncIndex() == nil || len(m.entries) != 0 {
		t.Fatal("bad digest")
	}
	b.Artifacts.Driver = a
	must(artifact.Sign(&b, signer))
	must(syncIndex())
	must(syncIndex())
	if calls.Load() != 2 || m.Approved(b) {
		t.Fatal("cache reuse or approval")
	}
	id := ID(b)
	must(m.Decide(id, "operator", true))
	m, err = Open(cfg, pub)
	must(err)
	if !m.Approved(b) {
		t.Fatal("approval lost")
	}
	mirror := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { m.Serve(w, r, id, r.URL.Query().Get("sha256")) }))
	defer mirror.Close()
	cache := artifact.Cache{Dir: filepath.Join(dir, "agent"), Key: pub, Transport: mirror.Client().Transport, Mirror: mirror.URL + "?sha256="}
	_, err = cache.Stage(context.Background(), b)
	must(err)
	must(m.Decide(id, "operator", false))
	cache.Dir = filepath.Join(dir, "second")
	if _, err = cache.Stage(context.Background(), b); err == nil || len(m.entries[id].History) != 2 {
		t.Fatal("revocation")
	}
}

func TestRequireSourceOrCatalog(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Open(Config{Directory: filepath.Join(t.TempDir(), "empty"), Interval: 60}, pub); err == nil {
		t.Fatal("empty repository accepted")
	}
}
