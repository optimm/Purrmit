package main

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/optimm/Purrmit/internal/vault"
)

type fakeCredentialStore struct {
	list   func() ([]string, error)
	add    func(string, []byte) error
	addAPI func(string, string, string, []byte) error
	remove func(string) error
}

func (s fakeCredentialStore) List() ([]string, error) { return s.list() }
func (s fakeCredentialStore) Add(name string, secret []byte) error {
	return s.add(name, secret)
}
func (s fakeCredentialStore) AddAPI(name, method, endpoint string, secret []byte) error {
	return s.addAPI(name, method, endpoint, secret)
}
func (s fakeCredentialStore) Remove(name string) error { return s.remove(name) }

func TestCredentialNamesAndUnavailable(t *testing.T) {
	app := newApp("unused", true)
	t.Cleanup(app.close)
	if names, err := app.ListCredentials(); names != nil || err != errVaultUnavailable {
		t.Fatalf("unconfigured list returned %v, %v", names, err)
	}
	for _, action := range []func(string) error{app.AddCredential, app.RemoveCredential} {
		for _, name := range []string{"", "Upper", "_start", "1start", "a name", "a\n", "aé", strings.Repeat("a", 64)} {
			if err := action(name); err != errCredentialName {
				t.Errorf("invalid name %q returned %v", name, err)
			}
		}
		for _, name := range []string{"a", "a-b_12", strings.Repeat("a", 63)} {
			if err := action(name); err != errVaultUnavailable {
				t.Errorf("unconfigured action with name %q returned %v", name, err)
			}
		}
	}
}

func TestListCredentials(t *testing.T) {
	app := newApp("unused", true)
	t.Cleanup(app.close)
	for _, tc := range []struct {
		name     string
		names    []string
		storeErr error
		wantErr  error
	}{
		{name: "names", names: []string{"alpha", "beta-1"}},
		{name: "empty"},
		{name: "unavailable", names: []string{"private"}, storeErr: vault.ErrUnavailable, wantErr: errVaultUnavailable},
		{name: "backend error", names: []string{"private"}, storeErr: errors.New("private details"), wantErr: errCredentialList},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app.credentials = &credentialActions{store: fakeCredentialStore{list: func() ([]string, error) {
				return tc.names, tc.storeErr
			}}}
			names, err := app.ListCredentials()
			if err != tc.wantErr {
				t.Fatalf("list returned %v, want %v", err, tc.wantErr)
			}
			if err != nil && names != nil || err == nil && (names == nil || !slices.Equal(names, tc.names)) {
				t.Errorf("unexpected list names %v", names)
			}
		})
	}
	if app.selected != "" || app.owned != nil {
		t.Fatal("listing credentials selected a workspace")
	}
}

func TestAddCredential(t *testing.T) {
	privateErr := errors.New("private details")
	for _, tc := range []struct {
		name      string
		input     string
		promptErr error
		storeErr  error
		shutdown  bool
		wantStore bool
		wantErr   error
	}{
		{name: "minimum", input: "x", wantStore: true},
		{name: "maximum UTF-8", input: strings.Repeat("é", vault.MaxBytes/2), wantStore: true},
		{name: "empty", wantErr: errCredentialSecret},
		{name: "oversize", input: strings.Repeat("é", vault.MaxBytes/2) + "x", wantErr: errCredentialSecret},
		{name: "invalid UTF-8", input: "\xff", wantErr: errCredentialSecret},
		{name: "native validation", input: "partial", promptErr: errCredentialSecret, wantErr: errCredentialSecret},
		{name: "canceled", input: "partial", promptErr: errVaultCanceled, wantErr: errVaultCanceled},
		{name: "dialog error", input: "partial", promptErr: privateErr, wantErr: errVaultDialog},
		{name: "closed during prompt", input: "test value", shutdown: true, wantErr: errVaultUnavailable},
		{name: "duplicate", input: "test value", storeErr: fmt.Errorf("private details: %w", vault.ErrExists), wantStore: true, wantErr: errCredentialExists},
		{name: "unavailable", input: "test value", storeErr: vault.ErrUnavailable, wantStore: true, wantErr: errVaultUnavailable},
		{name: "backend error", input: "test value", storeErr: privateErr, wantStore: true, wantErr: errCredentialAdd},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := newApp("unused", true)
			t.Cleanup(app.close)
			const credentialName = "api-key_1"
			buffer := []byte(tc.input + "extra")
			storeCalled := false
			app.credentials = &credentialActions{
				promptSecret: func(name string) ([]byte, error) {
					if name != credentialName {
						t.Errorf("prompt target was %q", name)
					}
					if tc.shutdown {
						app.close()
					}
					return buffer[:len(tc.input)], tc.promptErr
				},
				store: fakeCredentialStore{add: func(name string, secret []byte) error {
					storeCalled = true
					if name != credentialName || !bytes.Equal(secret, []byte(tc.input)) {
						t.Error("store received the wrong credential name or value")
					}
					return tc.storeErr
				}},
			}
			if err := app.AddCredential(credentialName); err != tc.wantErr || storeCalled != tc.wantStore {
				t.Errorf("add returned %v, want %v. Store called %v, want %v", err, tc.wantErr, storeCalled, tc.wantStore)
			}
			if !bytes.Equal(buffer, make([]byte, len(buffer))) {
				t.Error("credential buffer was not cleared")
			}
			if app.selected != "" || app.owned != nil {
				t.Fatal("adding a credential selected a workspace")
			}
		})
	}
}

func TestAddAPICredential(t *testing.T) {
	const name = "api-token"
	const method = "GET"
	const base = "https://api.example.com/v1/"
	endpoint := base + strings.Repeat("w", 200-len(base))
	const value = "fixture-only-token"
	privateErr := errors.New("private details")
	for _, tc := range []struct {
		name, wantCalls           string
		confirmed, closeOnConfirm bool
		confirmErr, promptErr     error
		storeErr, wantErr         error
	}{
		{name: "confirmed", confirmed: true, wantCalls: "CPS"},
		{name: "confirmation canceled", wantCalls: "C", wantErr: errVaultCanceled},
		{name: "dialog failed", confirmErr: privateErr, wantCalls: "C", wantErr: errVaultDialog},
		{name: "closed during confirmation", confirmed: true, closeOnConfirm: true, wantCalls: "C", wantErr: errVaultUnavailable},
		{name: "prompt canceled", confirmed: true, promptErr: errVaultCanceled, wantCalls: "CP", wantErr: errVaultCanceled},
		{name: "native token error", confirmed: true, promptErr: errCredentialSecret, wantCalls: "CP", wantErr: errCredentialAPIToken},
		{name: "rejected token", confirmed: true, storeErr: vault.ErrInvalidSecret, wantCalls: "CPS", wantErr: errCredentialAPIToken},
		{name: "duplicate", confirmed: true, storeErr: vault.ErrExists, wantCalls: "CPS", wantErr: errCredentialExists},
		{name: "backend error", confirmed: true, storeErr: privateErr, wantCalls: "CPS", wantErr: errCredentialAdd},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := newApp("unused", true)
			t.Cleanup(app.close)
			buffer := []byte(value + "extra")
			var calls strings.Builder
			app.credentials = &credentialActions{
				confirmAPI: func(gotName, gotMethod, gotEndpoint string) (bool, error) {
					calls.WriteByte('C')
					if gotName != name || gotMethod != method || gotEndpoint != endpoint {
						t.Error("confirmation received the wrong credential binding")
					}
					if tc.closeOnConfirm {
						app.close()
					}
					return tc.confirmed, tc.confirmErr
				},
				promptSecret: func(gotName string) ([]byte, error) {
					calls.WriteByte('P')
					if gotName != name {
						t.Error("prompt received the wrong credential name")
					}
					return buffer[:len(value)], tc.promptErr
				},
				store: fakeCredentialStore{addAPI: func(gotName, gotMethod, gotEndpoint string, token []byte) error {
					calls.WriteByte('S')
					if gotName != name || gotMethod != method || gotEndpoint != endpoint || !bytes.Equal(token, []byte(value)) {
						t.Error("store received the wrong credential binding or value")
					}
					return tc.storeErr
				}},
			}
			if err := app.AddAPICredential("invalid name", method, endpoint); err != errCredentialName {
				t.Errorf("invalid credential name returned %v", err)
			}
			if err := app.AddAPICredential(name, "POST", endpoint); err != errCredentialEndpoint {
				t.Errorf("invalid method returned %v", err)
			}
			if err := app.AddAPICredential(name, method, "https://api.example.com/v1/status?secret=fixture"); err != errCredentialEndpoint {
				t.Errorf("invalid endpoint returned %v", err)
			}
			if err := app.AddAPICredential(name, method, endpoint); err != tc.wantErr || calls.String() != tc.wantCalls {
				t.Errorf("add returned %v, want %v. Dialog and storage calls %q, want %q", err, tc.wantErr, &calls, tc.wantCalls)
			}
			if strings.Contains(tc.wantCalls, "P") && !bytes.Equal(buffer, make([]byte, len(buffer))) {
				t.Error("credential buffer was not cleared")
			}
		})
	}
}

func TestRemoveCredential(t *testing.T) {
	privateErr := errors.New("private details")
	for _, tc := range []struct {
		name       string
		confirmed  bool
		confirmErr error
		storeErr   error
		shutdown   bool
		wantStore  bool
		wantErr    error
	}{
		{name: "confirmed", confirmed: true, wantStore: true},
		{name: "canceled", wantErr: errVaultCanceled},
		{name: "dialog error", confirmed: true, confirmErr: privateErr, wantErr: errVaultDialog},
		{name: "closed during confirmation", confirmed: true, shutdown: true, wantErr: errVaultUnavailable},
		{name: "missing", confirmed: true, storeErr: vault.ErrNotFound, wantStore: true, wantErr: errCredentialNotFound},
		{name: "unavailable", confirmed: true, storeErr: vault.ErrUnavailable, wantStore: true, wantErr: errVaultUnavailable},
		{name: "backend error", confirmed: true, storeErr: privateErr, wantStore: true, wantErr: errCredentialRemove},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := newApp("unused", true)
			t.Cleanup(app.close)
			const credentialName = "api-key_1"
			confirmed, storeCalled := false, false
			app.credentials = &credentialActions{
				confirmRemove: func(name string) (bool, error) {
					if name != credentialName {
						t.Errorf("confirmation target was %q", name)
					}
					confirmed = tc.confirmed
					if tc.shutdown {
						app.close()
					}
					return tc.confirmed, tc.confirmErr
				},
				store: fakeCredentialStore{remove: func(name string) error {
					storeCalled = true
					if !confirmed || name != credentialName {
						t.Error("store received an unconfirmed removal target")
					}
					return tc.storeErr
				}},
			}
			if err := app.RemoveCredential(credentialName); err != tc.wantErr || storeCalled != tc.wantStore {
				t.Errorf("remove returned %v, want %v. Store called %v, want %v", err, tc.wantErr, storeCalled, tc.wantStore)
			}
			if app.selected != "" || app.owned != nil {
				t.Fatal("removing a credential selected a workspace")
			}
		})
	}
}
