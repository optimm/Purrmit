//go:build (darwin && !ios) || (linux && !android)

package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agent-security/internal/agentprofile"
)

func TestDesktopAgentExecutable(t *testing.T) {
	app := newApp("unused", true)
	t.Cleanup(app.close)
	want, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if path, err := app.AgentExecutable(); err != nil || !filepath.IsAbs(path) || path != want {
		t.Fatalf("executable = %q, %v, want %q", path, err, want)
	}
}

func TestDesktopAgentProfiles(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	app := newApp("unused", true)
	t.Cleanup(app.close)
	p := agentprofile.Profile{
		Name: "workspace", Agent: agentprofile.AgentCodex, Credential: "api_key",
		Action: agentprofile.ActionModelsList, Cap: 2, Minutes: 5,
	}
	if profiles, err := app.ListAgentProfiles(); err != nil || profiles == nil || len(profiles) != 0 {
		t.Fatalf("initial list = %v, %v", profiles, err)
	}
	if err := app.CreateAgentProfile(p); err != errVaultUnavailable {
		t.Fatalf("unconfigured create = %v", err)
	}
	var names []string
	app.credentials = &credentialActions{store: fakeCredentialStore{list: func() ([]string, error) {
		return names, nil
	}}}
	if err := app.CreateAgentProfile(p); err != errCredentialNotFound {
		t.Fatalf("missing credential create = %v", err)
	}
	names = []string{p.Credential}
	if err := app.CreateAgentProfile(p); err != nil {
		t.Fatal(err)
	}
	profiles, err := app.ListAgentProfiles()
	if err != nil {
		t.Fatal(err)
	}
	public, err := json.Marshal(profiles)
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"Name":"workspace","Agent":"codex","Credential":"api_key","Action":"openai.models.list","Cap":2,"Minutes":5}]`
	if string(public) != want {
		t.Fatalf("public profile fields = %s", public)
	}
	confirmed := false
	var confirmErr error
	app.vault = &vaultActions{confirm: func(title, message, action string) (bool, error) {
		if !strings.Contains(title, p.Name) || strings.Contains(title+message+action, p.Credential) || action != "Remove Profile" {
			t.Error("unexpected native confirmation")
		}
		return confirmed, confirmErr
	}}
	if err := app.DeleteAgentProfile(p.Name); err != errAgentProfileCanceled {
		t.Fatalf("canceled delete = %v", err)
	}
	confirmed, confirmErr = true, errors.New("private dialog error")
	if err := app.DeleteAgentProfile(p.Name); err != errAgentProfileDialog {
		t.Fatalf("failed confirmation = %v", err)
	}
	if _, err := agentprofile.Load(p.Name); err != nil {
		t.Fatalf("unconfirmed deletion affected profile: %v", err)
	}
	confirmErr = nil
	if err := app.DeleteAgentProfile(p.Name); err != nil {
		t.Fatal(err)
	}
	if profiles, err := app.ListAgentProfiles(); err != nil || len(profiles) != 0 {
		t.Fatalf("list after delete = %v, %v", profiles, err)
	}
	if app.selected != "" || app.owned != nil {
		t.Fatal("agent profile actions selected a broker")
	}
}

func TestDesktopAgentProfileTouchIDRequirement(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	app := newApp("unused", true)
	t.Cleanup(app.close)
	available := false
	app.touchIDAvailable = func() bool { return available }
	app.credentials = &credentialActions{store: fakeCredentialStore{list: func() ([]string, error) {
		return []string{"api_key"}, nil
	}}}
	profile := agentprofile.Profile{
		Name: "protected", Agent: agentprofile.AgentClaude, Credential: "api_key",
		Action: agentprofile.ActionModelsList, Cap: 2, Minutes: 5, RequireTouchID: true,
	}

	if app.TouchIDAvailable() {
		t.Fatal("Touch ID reported available before enrollment")
	}
	if err := app.CreateAgentProfile(profile); err != errTouchIDUnavailable {
		t.Fatalf("create required profile without Touch ID = %v", err)
	}
	if profiles, err := app.ListAgentProfiles(); err != nil || len(profiles) != 0 {
		t.Fatalf("failed create stored a profile: %v, %v", profiles, err)
	}

	available = true
	if !app.TouchIDAvailable() {
		t.Fatal("Touch ID reported unavailable after enrollment")
	}
	if err := app.CreateAgentProfile(profile); err != nil {
		t.Fatal(err)
	}
	profiles, err := app.ListAgentProfiles()
	if err != nil || len(profiles) != 1 || !profiles[0].RequireTouchID {
		t.Fatalf("list did not retain the Touch ID requirement: %v, %v", profiles, err)
	}
}
