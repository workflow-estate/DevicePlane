// Command fixturemanager runs the real approval API inside disposable test VMs.
// It trusts only the locally generated fixture key and uses ephemeral TLS.
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"log"
	"math/big"
	"net/http/httptest"
	"net/url"
	"os"
	"time"

	"github.com/workflow-estate/DevicePlane/internal/artifact"
	"github.com/workflow-estate/DevicePlane/internal/plane"
	"github.com/workflow-estate/DevicePlane/internal/repository"
)

func must(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
func main() {
	key, err := artifact.PublicKey("pub.pem")
	must(err)
	dir, err := os.MkdirTemp(".", "fixture-")
	must(err)
	entries := map[string]repository.Entry{}
	for _, name := range []string{"v2.json", "v3.json"} {
		data, err := os.ReadFile(name)
		must(err)
		var p plane.Plan
		must(json.Unmarshal(data, &p))
		entries[repository.ID(p.Bundle)] = repository.Entry{Bundle: p.Bundle}
	}
	data, err := json.Marshal(entries)
	must(err)
	must(os.WriteFile(dir+"/catalog.json", data, 0600))
	m, err := repository.Open(repository.Config{Directory: dir, Interval: 60}, key)
	must(err)
	for id := range entries {
		must(m.Decide(id, "fixture", true))
	}
	api, err := plane.Open(dir + "/state")
	must(err)
	h, err := api.ManagedFleet(key, m)
	must(err)
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	must(err)
	uri, err := url.Parse("spiffe://deviceplane/operator")
	must(err)
	leaf := &x509.Certificate{SerialNumber: big.NewInt(1), URIs: []*url.URL{uri}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
	raw, err := x509.CreateCertificate(rand.Reader, leaf, leaf, pub, priv)
	must(err)
	cert, err := x509.ParseCertificate(raw)
	must(err)
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	srv := httptest.NewUnstartedServer(h)
	srv.TLS = &tls.Config{ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: pool, MinVersion: tls.VersionTLS13}
	srv.StartTLS()
	save := func(name, kind string, b []byte) {
		must(os.WriteFile(dir+"/"+name, pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: b}), 0600))
	}
	save("ca", "CERTIFICATE", srv.Certificate().Raw)
	save("cert", "CERTIFICATE", raw)
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	must(err)
	save("key", "PRIVATE KEY", der)
	env := fmt.Sprintf("export DEVICEPLANE_URL=%s DP_CA=%s/ca DP_CERT=%s/cert DP_KEY=%s/key\n", srv.URL, dir, dir, dir)
	must(os.WriteFile(dir+"/env", []byte(env), 0600))
	must(os.Rename(dir+"/env", "dp-fixture.env"))
	select {}
}
