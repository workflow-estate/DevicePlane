// Package artifact verifies signed release metadata and stages local payloads.
package artifact

import (
	"crypto/ed25519"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"os"

	"github.com/workflow-estate/DevicePlane/sdk"
)

func readPEM(path, kind string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(data)
	if block == nil || block.Type != kind {
		return nil, errors.New("expected PEM " + kind)
	}
	return block.Bytes, nil
}

func PublicKey(path string) (ed25519.PublicKey, error) {
	der, err := readPEM(path, "PUBLIC KEY")
	if err != nil {
		return nil, err
	}
	k, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return nil, err
	}
	key, ok := k.(ed25519.PublicKey)
	if !ok {
		return nil, errors.New("expected Ed25519 public key")
	}
	return key, nil
}

func message(b sdk.Bundle) ([]byte, error) {
	b.Signature = nil
	data, err := json.Marshal(b)
	return append([]byte("DevicePlane/bundle/v1\n"), data...), err
}

// Sign is for the release operator. Agents only need the public key.
func Sign(b *sdk.Bundle, path string) error {
	der, err := readPEM(path, "PRIVATE KEY")
	if err != nil {
		return err
	}
	k, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		return err
	}
	key, ok := k.(ed25519.PrivateKey)
	if !ok {
		return errors.New("expected Ed25519 private key")
	}
	if b.Artifacts == nil {
		return errors.New("missing artifacts")
	}
	msg, err := message(*b)
	if err != nil {
		return err
	}
	signed := *b
	signed.Signature = ed25519.Sign(key, msg)
	if err := signed.Validate(); err != nil {
		return err
	}
	*b = signed
	return nil
}
