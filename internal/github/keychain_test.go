package github

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"testing"
)

func TestAppKeyVerificationClearsLoadedPEM(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der := x509.MarshalPKCS1PrivateKey(key)
	defer clear(der)
	valid := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: der})
	defer clear(valid)

	for _, tc := range []struct {
		name string
		data []byte
		err  error
		want error
	}{
		{name: "valid", data: bytes.Clone(valid)},
		{name: "invalid", data: []byte(canary), want: errAppKey},
		{name: "load failure", data: []byte(canary), err: errors.New(canary), want: errAppKey},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := verifyAppKey(42, func(appID int64) ([]byte, error) {
				if appID != 42 {
					t.Fatal("unexpected GitHub App ID")
				}
				return tc.data, tc.err
			})
			if err != tc.want {
				t.Fatal("unexpected verification result")
			}
			if !bytes.Equal(tc.data, make([]byte, len(tc.data))) {
				t.Fatal("verification retained the loaded key buffer")
			}
		})
	}
}

func TestAppKeyRejectsInvalidInput(t *testing.T) {
	if err := AddAppKey(42, []byte(canary)); err != errAppKey {
		t.Fatal("expected a generic failure for invalid PEM")
	}
	if err := AddAppKey(42, bytes.Repeat([]byte(" "), maxPEMBytes+1)); err != errAppKey {
		t.Fatal("expected a generic failure for oversized input")
	}
	if err := VerifyAppKey(0); err != errAppKey {
		t.Fatal("expected a generic failure for missing App ID")
	}
	if err := RemoveAppKey(-1); err != errAppKey {
		t.Fatal("expected a generic failure for an invalid App ID")
	}
}
