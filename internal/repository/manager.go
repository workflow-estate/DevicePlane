// Package repository mirrors signed DevicePlane bundles from HTTPS indexes.
package repository

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/workflow-estate/DevicePlane/internal/artifact"
	"github.com/workflow-estate/DevicePlane/sdk"
)

type Source struct {
	Index     string `json:"index"`
	TokenFile string `json:"token_file,omitempty"`
}
type Config struct {
	Directory string   `json:"directory"`
	Sources   []Source `json:"sources"`
	Interval  int      `json:"interval_seconds"`
}
type Decision struct {
	At       time.Time `json:"at"`
	Operator string    `json:"operator"`
	Approved bool      `json:"approved"`
}
type Entry struct {
	Bundle     sdk.Bundle `json:"bundle"`
	Discovered time.Time  `json:"discovered"`
	History    []Decision `json:"history"`
}

func (e Entry) approved() bool { return len(e.History) > 0 && e.History[len(e.History)-1].Approved }

type Manager struct {
	cfg     Config
	cache   artifact.Cache
	mu      sync.RWMutex
	entries map[string]Entry
}

func ID(b sdk.Bundle) string {
	data, _ := json.Marshal(b)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func Open(cfg Config, key ed25519.PublicKey) (*Manager, error) {
	if cfg.Directory == "" || cfg.Interval < 1 || cfg.Interval > 86400 || len(key) != ed25519.PublicKeySize {
		return nil, errors.New("require repository directory, trust key and interval_seconds 1..86400")
	}
	for _, s := range cfg.Sources {
		u, err := url.Parse(s.Index)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" {
			return nil, errors.New("invalid HTTPS repository index")
		}
	}
	if err := os.MkdirAll(cfg.Directory, 0700); err != nil {
		return nil, err
	}
	info, err := os.Lstat(cfg.Directory)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("require private repository directory")
	}
	m := &Manager{cfg: cfg, cache: artifact.Cache{Dir: filepath.Join(cfg.Directory, "objects"), Key: key}, entries: map[string]Entry{}}
	data, err := os.ReadFile(filepath.Join(cfg.Directory, "catalog.json"))
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if err == nil && (json.Unmarshal(data, &m.entries) != nil || m.entries == nil) {
		return nil, errors.New("invalid catalog")
	}
	if len(cfg.Sources) == 0 && len(m.entries) == 0 {
		return nil, errors.New("require a repository source or populated catalog")
	}
	for id, e := range m.entries {
		if ID(e.Bundle) != id || m.cache.Authenticate(e.Bundle) != nil {
			return nil, errors.New("catalog signature or ID mismatch")
		}
	}
	return m, nil
}

// put runs with the write lock held. Publish only after atomic replacement.
func (m *Manager) put(id string, e Entry) error {
	next := make(map[string]Entry, len(m.entries)+1)
	for k, v := range m.entries {
		next[k] = v
	}
	next[id] = e
	f, err := os.CreateTemp(m.cfg.Directory, ".catalog-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(next)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = os.Rename(f.Name(), filepath.Join(m.cfg.Directory, "catalog.json")); err == nil {
		m.entries = next
	}
	return err
}

type upstream struct {
	origin    *url.URL
	token     string
	transport http.RoundTripper
}

func (u upstream) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Scheme != "https" || r.URL.Host != u.origin.Host || r.URL.User != nil || r.URL.RawQuery != "" {
		return nil, errors.New("outside repository origin")
	}
	req := r.Clone(r.Context())
	if u.token != "" {
		req.Header.Set("Authorization", "Bearer "+u.token)
	}
	return u.transport.RoundTrip(req)
}
func (m *Manager) syncSource(ctx context.Context, s Source) error {
	req, err := http.NewRequestWithContext(ctx, "GET", s.Index, nil)
	if err != nil {
		return err
	}
	u := upstream{origin: req.URL, transport: m.cache.Transport}
	if u.transport == nil {
		u.transport = http.DefaultTransport
	}
	if s.TokenFile != "" {
		data, err := os.ReadFile(s.TokenFile)
		if err != nil {
			return errors.New("cannot read token file")
		}
		u.token = strings.TrimSpace(string(data))
		if u.token == "" {
			return errors.New("empty repository token")
		}
	}
	client := http.Client{Transport: u, Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return errors.New("index request failed")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return fmt.Errorf("index HTTP %d", res.StatusCode)
	}
	const limit = 4 << 20
	data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	var bundles []sdk.Bundle
	if err != nil || len(data) > limit || json.Unmarshal(data, &bundles) != nil {
		return errors.New("invalid or oversized index")
	}
	cache := m.cache
	cache.Transport = u
	var failed int
	for _, b := range bundles {
		if err := m.mirror(ctx, cache, b, u.origin.Host); err != nil {
			failed++
			log.Printf("repository bundle %s rejected: %v", ID(b), err)
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d bundles rejected", failed)
	}
	return nil
}
func (m *Manager) mirror(ctx context.Context, c artifact.Cache, b sdk.Bundle, host string) error {
	if err := c.Authenticate(b); err != nil {
		return err
	}
	for _, a := range []sdk.Artifact{b.Artifacts.Firmware, b.Artifacts.Driver} {
		if a.URL == "" {
			continue
		}
		u, err := url.Parse(a.URL)
		if err != nil || u.Host != host || u.RawQuery != "" {
			return errors.New("expected same-origin artifact without query")
		}
	}
	if _, err := c.Stage(ctx, b); err != nil {
		return err
	}
	id := ID(b)
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.entries[id]; ok {
		return nil
	}
	return m.put(id, Entry{Bundle: b, Discovered: time.Now().UTC()})
}
func (m *Manager) Run(ctx context.Context) {
	for {
		for i, s := range m.cfg.Sources {
			if err := m.syncSource(ctx, s); err != nil {
				log.Printf("repository %d: %v", i, err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Duration(m.cfg.Interval) * time.Second):
		}
	}
}
func (m *Manager) Approved(b sdk.Bundle) bool { return m.ApprovedID(ID(b)) }
func (m *Manager) ApprovedID(id string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.entries[id].approved()
}
func (m *Manager) Catalog(w http.ResponseWriter) {
	m.mu.RLock()
	data, err := json.Marshal(m.entries)
	m.mu.RUnlock()
	if err != nil {
		http.Error(w, "catalog unavailable", 500)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write(data)
}
func (m *Manager) Decide(id, operator string, approve bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.entries[id]
	if !ok {
		return errors.New("unknown release")
	}
	if e.approved() == approve {
		return nil
	}
	e.History = append(e.History, Decision{time.Now().UTC(), operator, approve})
	return m.put(id, e)
}
func (m *Manager) Serve(w http.ResponseWriter, r *http.Request, id, digest string) {
	m.mu.RLock()
	e := m.entries[id]
	m.mu.RUnlock()
	if !e.approved() || digest == "" || (e.Bundle.Artifacts.Driver.SHA256 != digest && e.Bundle.Artifacts.Firmware.SHA256 != digest) {
		http.Error(w, "forbidden", 403)
		return
	}
	f, err := os.Open(filepath.Join(m.cache.Dir, digest))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	http.NewResponseController(w).SetWriteDeadline(time.Now().Add(15 * time.Minute))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/octet-stream")
	io.Copy(w, f)
}
