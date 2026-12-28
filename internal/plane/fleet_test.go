package plane

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/workflow-estate/DevicePlane/internal/artifact"
	"github.com/workflow-estate/DevicePlane/internal/repository"
	"github.com/workflow-estate/DevicePlane/sdk"
)

func TestFleetTLS(t *testing.T) {
	dir := t.TempDir()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	must(err)
	der, err := x509.MarshalPKCS8PrivateKey(key)
	must(err)
	signer := filepath.Join(dir, "signer.pem")
	must(os.WriteFile(signer, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0600))
	caPub, caKey, err := ed25519.GenerateKey(rand.Reader)
	must(err)
	ca := &x509.Certificate{Subject: pkix.Name{CommonName: "test"}, SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), BasicConstraintsValid: true, IsCA: true, KeyUsage: x509.KeyUsageCertSign}
	raw, err := x509.CreateCertificate(rand.Reader, ca, ca, caPub, caKey)
	must(err)
	root, err := x509.ParseCertificate(raw)
	must(err)
	pool := x509.NewCertPool()
	pool.AddCert(root)
	certs := map[string]tls.Certificate{}
	for n, identity := range []string{"operator", "agent/a", "agent/b"} {
		u, err := url.Parse("spiffe://deviceplane/" + identity)
		must(err)
		pk, sk, err := ed25519.GenerateKey(rand.Reader)
		must(err)
		leaf := &x509.Certificate{SerialNumber: big.NewInt(int64(n + 2)), NotBefore: ca.NotBefore, NotAfter: ca.NotAfter, URIs: []*url.URL{u}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
		raw, err := x509.CreateCertificate(rand.Reader, leaf, root, pk, caKey)
		must(err)
		certs[identity] = tls.Certificate{Certificate: [][]byte{raw}, PrivateKey: sk}
	}
	path := filepath.Join(dir, "fleet.json")
	var manager *repository.Manager
	start := func() *httptest.Server {
		api, err := Open(path)
		must(err)
		h, err := api.ManagedFleet(pub, manager)
		must(err)
		ts := httptest.NewUnstartedServer(h)
		ts.TLS = &tls.Config{MinVersion: tls.VersionTLS13, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: pool}
		ts.StartTLS()
		t.Cleanup(ts.Close)
		return ts
	}
	p := Plan{Targets: []string{"a", "b"}, Bundle: Bundle{Module: "dp_fixture", Model: "fixture", From: Pair{Firmware: "1", Driver: "1"}, To: Pair{Firmware: "1", Driver: "2"}, Order: []string{"driver"}, Artifacts: &sdk.Artifacts{Driver: sdk.Artifact{URL: "https://example.invalid/test.ko", SHA256: strings.Repeat("a", 64), Size: 1}}}}
	api0, err := Open(path)
	must(err)
	if _, err = api0.ManagedFleet(pub, nil); err == nil {
		t.Fatal("nil manager accepted")
	}
	must(artifact.Sign(&p.Bundle, signer))
	repo := filepath.Join(dir, "repo")
	must(os.MkdirAll(filepath.Join(repo, "objects"), 0700))
	release := repository.ID(p.Bundle)
	catalog, err := json.Marshal(map[string]repository.Entry{release: {Bundle: p.Bundle}})
	must(err)
	must(os.WriteFile(filepath.Join(repo, "catalog.json"), catalog, 0600))
	digest := p.Bundle.Artifacts.Driver.SHA256
	must(os.WriteFile(filepath.Join(repo, "objects", digest), []byte("x"), 0600))
	manager, err = repository.Open(repository.Config{Directory: repo, Interval: 60}, pub)
	must(err)

	ts := start()
	call := func(who, route string, body any, want int) []byte {
		t.Helper()
		data, err := json.Marshal(body)
		must(err)
		transport := ts.Client().Transport.(*http.Transport).Clone()
		transport.TLSClientConfig.Certificates = []tls.Certificate{certs[who]}
		transport.DisableKeepAlives = true
		client := &http.Client{Transport: transport, Timeout: 5 * time.Second}
		method := "POST"
		if body == nil {
			method = "GET"
		}
		req, err := http.NewRequest(method, ts.URL+"/v1/"+route, bytes.NewReader(data))
		must(err)
		resp, err := client.Do(req)
		must(err)
		defer resp.Body.Close()
		buf := new(bytes.Buffer)
		_, err = buf.ReadFrom(resp.Body)
		must(err)
		if resp.StatusCode != want {
			t.Fatalf("%s %s got %d: %s", who, route, resp.StatusCode, buf)
		}
		return buf.Bytes()
	}

	for _, id := range p.Targets {
		d := Device{ID: id, Model: p.Bundle.Model, Module: p.Bundle.Module, Provider: "linux-driver", Owner: "host", Current: p.Bundle.From}
		call("agent/"+id, "devices", d, 204)
	}
	call("agent/a", "job?id=b", nil, 403)
	call("agent/a", "rollouts", p, 403)
	call("operator", "rollouts", p, 409)
	call("operator", "approval?release="+release, nil, 403)
	call("operator", "approve?release="+release, p, 204)
	var approved string
	must(json.Unmarshal(call("operator", "approval?release="+release, nil, 200), &approved))
	if approved != release {
		t.Fatal("wrong release approval")
	}
	call("agent/a", "approval?release="+release, nil, 403)
	call("operator", "rollouts", p, 204)
	claim := Claim{ID: "a", Rollout: 1}
	result := Result{ID: "a", Rollout: 1, Observed: p.Bundle.From, Steps: []string{"rolled-back"}}
	call("agent/a", "results", result, 409)
	call("agent/b", "claim", claim, 409)
	call("agent/a", "claim", claim, 204)
	ts.Close()
	ts = start()
	call("agent/a", "claim", claim, 409)
	call("agent/b", "results", result, 409)
	call("agent/a", "results", result, 204)
	call("agent/a", "results", result, 204)
	if strings.TrimSpace(string(call("agent/b", "job?id=b", nil, 200))) != "null" {
		t.Fatal("failed canary advanced")
	}
	call("operator", "rollouts", p, 204)
	for _, id := range p.Targets {
		call("agent/"+id, "claim", Claim{ID: id, Rollout: 2}, 204)
		call("agent/"+id, "results", Result{ID: id, Rollout: 2, Healthy: true, Observed: p.Bundle.To, Steps: []string{"updated"}}, 204)
	}
	var s State
	must(json.Unmarshal(call("operator", "state", nil, 200), &s))
	if s.History[0].Status != "failed" || s.History[1].Status != "succeeded" {
		t.Fatal(s)
	}
	api, err := Open(path)
	must(err)
	w := httptest.NewRecorder()
	api.ServeHTTP(w, httptest.NewRequest("GET", "/v1/state", nil))
	if w.Code != 403 {
		t.Fatal("fleet snapshot exposed over plaintext")
	}
	ts.Close()
	path = filepath.Join(dir, "managed.json")
	must(manager.Decide(release, "test", false))
	ts = start()

	call("agent/a", "catalog", nil, 403)
	call("operator", "catalog", nil, 200)
	call("operator", "rollouts", p, 409)
	call("agent/a", "approve?release="+release, p, 403)
	call("operator", "approve?release="+release, p, 204)
	for _, id := range p.Targets {
		d := s.Devices[id]
		d.Current = p.Bundle.From
		call("agent/"+id, "devices", d, 204)
	}
	call("operator", "rollouts", p, 204)
	route := "artifacts?release=" + release + "&sha256=" + digest
	call("agent/b", route, nil, 403)
	call("agent/a", route+"0", nil, 403)
	call("agent/a", route, nil, 403)
	var job Job
	must(json.Unmarshal(call("agent/a", "job?id=a", nil, 200), &job))
	call("agent/a", route, nil, 200)
	call("agent/b", route, nil, 403)
	call("agent/a", route+"0", nil, 403)
	if !job.Mirrored {
		t.Fatal("expected mirror")
	}
	call("operator", "revoke?release="+release, p, 204)
	call("agent/a", route, nil, 403)
	call("agent/a", "claim", Claim{ID: "a", Rollout: 1}, 409)
	ts.Close()
	path = filepath.Join(dir, "lifecycle.json")
	ts = start()
	entries := map[string]repository.Entry{}
	devices := map[string]Device{}
	for _, id := range p.Targets {
		target := sdk.FirmwareTarget{Backend: "devlink", Device: "pci/0000:01:00.0", Serial: id, VersionKey: "fw"}
		d := Device{ID: id, Provider: "linux-lifecycle", Model: "fixture", Owner: "host", Module: "dp_fixture", TargetID: TargetID(target), Current: p.Bundle.From}
		devices[id] = d
		call("agent/"+id, "devices", d, 204)
		fw := Bundle{Model: d.Model, From: d.Current, To: Pair{Driver: "1", Firmware: "2"}, Order: []string{"firmware"}, FirmwareTarget: &target, Artifacts: &sdk.Artifacts{Firmware: p.Bundle.Artifacts.Driver}}
		must(artifact.Sign(&fw, signer))
		entries[repository.ID(fw)] = repository.Entry{Bundle: fw, History: []repository.Decision{{Approved: true}}}
	}
	driver := p.Bundle
	driver.From.Firmware = "2"
	driver.To.Firmware = "2"
	must(artifact.Sign(&driver, signer))
	entries[repository.ID(driver)] = repository.Entry{Bundle: driver, History: []repository.Decision{{Approved: true}}}
	ts.Close()
	catalog, err = json.Marshal(entries)
	must(err)
	must(os.WriteFile(filepath.Join(repo, "catalog.json"), catalog, 0600))
	manager, err = repository.Open(repository.Config{Directory: repo, Interval: 60}, pub)
	must(err)
	ts = start()
	goal := Goal{Targets: p.Targets, To: driver.To}
	plan, err := Prepare(goal, State{Fleet: true, Devices: devices}, entries)
	must(err)
	if len(plan.Sequences["a"]) != 2 {
		t.Fatal(plan)
	}
	first := plan.Sequences["a"][0]
	plan.Sequences["a"][0] = plan.Sequences["b"][0]
	call("operator", "rollouts", plan, 409)
	plan.Sequences["a"][0] = first
	call("operator", "revoke?release="+repository.ID(driver), plan, 204)
	call("operator", "rollouts", plan, 409)
	call("operator", "approve?release="+repository.ID(driver), plan, 204)
	call("operator", "rollouts", plan, 204)
	var previous Result
	for _, id := range p.Targets {
		for i, b := range plan.Sequences[id] {
			if id == "a" && string(bytes.TrimSpace(call("agent/b", "job?id=b", nil, 200))) != "null" {
				t.Fatal("canary bypass")
			}
			var current Job
			must(json.Unmarshal(call("agent/"+id, "job?id="+id, nil, 200), &current))
			if current.Step != i+1 || current.Count != 2 || current.Claimed || repository.ID(current.Bundle) != repository.ID(b) {
				t.Fatal(current)
			}
			call("agent/"+id, "claim", Claim{ID: id, Rollout: 1, Step: i}, 409)
			call("agent/"+id, "claim", Claim{ID: id, Rollout: 1, Step: i + 1}, 204)
			if i == 0 {
				ts.Close()
				ts = start()
				must(json.Unmarshal(call("agent/"+id, "job?id="+id, nil, 200), &current))
				if !current.Claimed {
					t.Fatal("claim lost")
				}
			}
			v := Result{ID: id, Rollout: 1, Step: i + 1, Healthy: true, Observed: b.To, Steps: []string{"drained", "verified", "healthy"}}
			if id == "b" && i == 1 {
				v.Healthy = false
				v.Steps = []string{"quarantined"}
			}
			call("agent/"+id, "results", v, 204)
			call("agent/"+id, "results", v, 204)
			previous = v
		}
	}
	var end State
	must(json.Unmarshal(call("operator", "state", nil, 200), &end))
	if end.Quarantine["b"] != 1 || end.History[0].Status != "failed" || len(end.History[0].Results) != 4 || previous.Healthy {
		t.Fatal(end)
	}
	action := Maintenance{Action: "clear-quarantine", ID: "b", Rollout: 1}
	call("agent/b", "maintenance", action, 403)
	call("operator", "maintenance", action, 204)
	call("operator", "maintenance", action, 409)

}
