package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/optimm/Purrmit/internal/credentialpolicy"
)

func TestCredentialPolicyBridge(t *testing.T) {
	app := newApp("unused", true)
	t.Cleanup(app.close)
	const name = "test-credential"
	path := filepath.Join(t.TempDir(), name+".json")
	policy := credentialpolicy.Policy{Credential: name, Agent: credentialpolicy.AgentEither,
		Action: credentialpolicy.ActionAPIRead, Cap: 3, Minutes: 7, RequireTouchID: true}
	credentialExists := true
	app.credentials = &credentialActions{store: fakeCredentialStore{list: func() ([]string, error) {
		if credentialExists {
			return []string{name}, nil
		}
		return nil, nil
	}}}
	app.credentialPolicies = &credentialPolicyActions{
		load: func(target string) (*credentialpolicy.Policy, error) {
			if target != name {
				t.Fatalf("unexpected policy target %q", target)
			}
			data, err := os.ReadFile(path)
			if errors.Is(err, os.ErrNotExist) {
				return nil, nil
			}
			if err != nil {
				return nil, err
			}
			var stored credentialpolicy.Policy
			err = json.Unmarshal(data, &stored)
			return &stored, err
		},
		save: func(p credentialpolicy.Policy) error {
			data, err := json.Marshal(p)
			if err != nil {
				return err
			}
			return os.WriteFile(path, data, 0600)
		},
		remove: func(target string) error {
			if target != name {
				t.Fatalf("unexpected reset target %q", target)
			}
			return os.Remove(path)
		},
	}
	allow, dialogs := false, 0
	app.vault = &vaultActions{confirm: func(title, message, action string) (bool, error) {
		dialogs++
		if app.vaultMu.TryLock() {
			app.vaultMu.Unlock()
			t.Error("policy confirmation did not hold the Vault lock")
		}
		if !strings.Contains(title, name) {
			t.Errorf("dialog title did not name the credential: %q", title)
		}
		for _, scope := range []string{name, "Verified Codex CLI or Claude Code", "api.read", "3 upstream attempts", "7 minutes", "Touch ID: Required"} {
			if !strings.Contains(message, scope) {
				t.Errorf("dialog did not show %q: %q", scope, message)
			}
		}
		if action == "Reset Policy" && !strings.Contains(message, "manual sessions will follow their normal approval flows") {
			t.Errorf("reset dialog did not show the effect: %q", message)
		}
		return allow, nil
	}}
	assertStored := func(want *credentialpolicy.Policy) {
		t.Helper()
		got, err := app.GetCredentialPolicy(name)
		if err != nil || (got == nil) != (want == nil) || got != nil && *got != *want {
			t.Fatalf("loaded policy %+v, error %v, want %+v", got, err, want)
		}
	}

	assertStored(nil)
	if err := app.RemoveCredentialPolicy(name); err != nil || dialogs != 0 {
		t.Fatalf("reset of absent policy returned %v after %d dialogs", err, dialogs)
	}
	if err := app.SaveCredentialPolicy(policy); err != errCredentialPolicyCanceled {
		t.Fatalf("canceled save returned %v", err)
	}
	assertStored(nil)
	allow = true
	if err := app.SaveCredentialPolicy(policy); err != nil {
		t.Fatal(err)
	}
	assertStored(&policy)
	allow = false
	if err := app.RemoveCredentialPolicy(name); err != errCredentialPolicyCanceled {
		t.Fatalf("canceled reset returned %v", err)
	}
	assertStored(&policy)
	credentialExists = false
	if err := app.RemoveCredentialPolicy(name); err != errCredentialNotFound || dialogs != 3 {
		t.Fatalf("reset of missing credential returned %v after %d dialogs", err, dialogs)
	}
	credentialExists = true
	assertStored(&policy)
	allow = true
	if err := app.RemoveCredentialPolicy(name); err != nil || dialogs != 4 {
		t.Fatalf("confirmed reset returned %v after %d dialogs", err, dialogs)
	}
	assertStored(nil)
}

func TestCredentialPolicyBridgeRejectsInvalidOrUnavailableMutations(t *testing.T) {
	app := newApp("unused", true)
	t.Cleanup(app.close)
	const name = "fixture"
	policy := credentialpolicy.Policy{Credential: name, Agent: credentialpolicy.AgentBlocked,
		Action: credentialpolicy.ActionModelsList, Cap: 1, Minutes: 1}
	privateErr := errors.New("private failure details")
	credentialExists, shutdown := false, false
	var dialogErr error
	app.credentials = &credentialActions{store: fakeCredentialStore{list: func() ([]string, error) {
		if credentialExists {
			return []string{name}, nil
		}
		return nil, nil
	}}}
	dialogs, writes := 0, 0
	app.vault = &vaultActions{confirm: func(_, _, _ string) (bool, error) {
		dialogs++
		if shutdown {
			app.close()
		}
		return true, dialogErr
	}}
	app.credentialPolicies = &credentialPolicyActions{
		load: func(string) (*credentialpolicy.Policy, error) { return &policy, privateErr },
		save: func(credentialpolicy.Policy) error { writes++; return privateErr },
	}
	invalid := policy
	invalid.Cap = 0
	if err := app.SaveCredentialPolicy(invalid); err != errCredentialPolicyInvalid {
		t.Fatalf("invalid blocked policy returned %v", err)
	}
	if err := app.SaveCredentialPolicy(policy); err != errCredentialNotFound || dialogs != 0 || writes != 0 {
		t.Fatalf("save for missing credential returned %v after %d dialogs and %d writes", err, dialogs, writes)
	}
	credentialExists = true
	if p, err := app.GetCredentialPolicy(name); p != nil || err != errCredentialPolicyLoad {
		t.Fatalf("load failure returned %v, %v", p, err)
	}
	if err := app.SaveCredentialPolicy(policy); err != errCredentialPolicySave || writes != 1 {
		t.Fatalf("store failure returned %v after %d writes", err, writes)
	}
	dialogErr = privateErr
	if err := app.SaveCredentialPolicy(policy); err != errCredentialPolicyDialog || writes != 1 {
		t.Fatalf("dialog failure returned %v after %d writes", err, writes)
	}
	dialogErr = nil
	shutdown = true
	if err := app.SaveCredentialPolicy(policy); err != errCredentialPolicyUnavailable || writes != 1 {
		t.Fatalf("save after shutdown returned %v after %d writes", err, writes)
	}
}
