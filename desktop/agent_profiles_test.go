//go:build (darwin && !ios) || (linux && !android)

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/optimm/Purrmit/internal/agentprofile"
	"github.com/optimm/Purrmit/internal/credentialpolicy"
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
	policyReads := 0
	app.credentialPolicies = &credentialPolicyActions{load: func(string) (*credentialpolicy.Policy, error) {
		policyReads++
		return nil, nil
	}}
	if err := app.CreateAgentProfile(p); err != errCredentialNotFound {
		t.Fatalf("missing credential create = %v", err)
	}
	if policyReads != 0 {
		t.Fatal("creating a profile for a missing credential read its policy")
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
	app.credentialPolicies = &credentialPolicyActions{load: func(name string) (*credentialpolicy.Policy, error) {
		return &credentialpolicy.Policy{Credential: name, Agent: credentialpolicy.AgentClaude,
			Action: credentialpolicy.ActionModelsList, Cap: 2, Minutes: 5, RequireTouchID: true}, nil
	}}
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

func TestDesktopAgentProfileRejectsDisallowedCredentialPolicy(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	app := newApp("unused", true)
	t.Cleanup(app.close)
	profile := agentprofile.Profile{Name: "workspace", Credential: "api_key", Agent: agentprofile.AgentCodex,
		Action: agentprofile.ActionModelsList, Cap: 2, Minutes: 5}
	app.credentials = &credentialActions{store: fakeCredentialStore{list: func() ([]string, error) {
		return []string{profile.Credential}, nil
	}}}
	assertDenied := func(t *testing.T, want error) {
		t.Helper()
		if err := app.CreateAgentProfile(profile); err != want {
			t.Fatalf("create returned %v, want %v", err, want)
		}
		if _, err := agentprofile.Load(profile.Name); err != agentprofile.ErrNotFound {
			t.Fatalf("denied creation changed local profiles: %v", err)
		}
	}
	t.Run("missing policy bridge", func(t *testing.T) {
		assertDenied(t, errCredentialPolicyUnavailable)
	})
	t.Run("missing policy loader", func(t *testing.T) {
		app.credentialPolicies = &credentialPolicyActions{}
		assertDenied(t, errCredentialPolicyUnavailable)
	})
	for _, tc := range []struct {
		name   string
		change func(*credentialpolicy.Policy)
		want   error
	}{
		{name: "policy storage error", want: errCredentialPolicyLoad},
		{name: "returned wrong credential", change: func(p *credentialpolicy.Policy) { p.Credential = "other_key" }, want: errCredentialPolicyLoad},
		{name: "invalid stored policy", change: func(p *credentialpolicy.Policy) { p.Cap = -1 }, want: errCredentialPolicyLoad},
		{name: "blocked launcher", change: func(p *credentialpolicy.Policy) { p.Agent = credentialpolicy.AgentBlocked }, want: errAgentProfilePolicy},
		{name: "different launcher", change: func(p *credentialpolicy.Policy) { p.Agent = credentialpolicy.AgentClaude }, want: errAgentProfilePolicy},
		{name: "different action", change: func(p *credentialpolicy.Policy) { p.Action = credentialpolicy.ActionAPIRead }, want: errAgentProfilePolicy},
		{name: "lower attempt cap", change: func(p *credentialpolicy.Policy) { p.Cap-- }, want: errAgentProfilePolicy},
		{name: "shorter lifetime", change: func(p *credentialpolicy.Policy) { p.Minutes-- }, want: errAgentProfilePolicy},
		{name: "requires Touch ID", change: func(p *credentialpolicy.Policy) { p.RequireTouchID = true }, want: errAgentProfilePolicy},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app.credentialPolicies = &credentialPolicyActions{load: func(name string) (*credentialpolicy.Policy, error) {
				if name != profile.Credential {
					t.Fatalf("loaded policy for %q, want %q", name, profile.Credential)
				}
				if app.vaultMu.TryLock() {
					app.vaultMu.Unlock()
					t.Fatal("profile creation read policy outside the Vault lock")
				}
				if tc.change == nil {
					return nil, errors.New("private storage error")
				}
				policy := credentialpolicy.Policy{Credential: name, Agent: credentialpolicy.AgentEither,
					Action: profile.Action, Cap: profile.Cap, Minutes: profile.Minutes}
				tc.change(&policy)
				return &policy, nil
			}}
			assertDenied(t, tc.want)
		})
	}
}

func TestDesktopAgentProfileRechecksChangedCredentialPolicy(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	app := newApp("unused", true)
	t.Cleanup(app.close)
	profile := agentprofile.Profile{Name: "workspace", Credential: "api_key", Agent: agentprofile.AgentCodex,
		Action: agentprofile.ActionModelsList, Cap: 2, Minutes: 5}
	app.credentials = &credentialActions{store: fakeCredentialStore{list: func() ([]string, error) {
		return []string{profile.Credential}, nil
	}}}
	current := credentialpolicy.Policy{Credential: profile.Credential, Agent: credentialpolicy.AgentEither,
		Action: profile.Action, Cap: profile.Cap, Minutes: profile.Minutes}
	app.credentialPolicies = &credentialPolicyActions{
		load: func(string) (*credentialpolicy.Policy, error) {
			copy := current
			return &copy, nil
		},
		save: func(policy credentialpolicy.Policy) error {
			current = policy
			return nil
		},
	}
	app.vault = &vaultActions{confirm: func(string, string, string) (bool, error) { return true, nil }}
	preview, err := app.GetCredentialPolicy(profile.Credential)
	if err != nil || preview == nil || preview.Cap != profile.Cap {
		t.Fatalf("preview policy = %v, %v", preview, err)
	}
	tightened := *preview
	tightened.Cap--
	if err := app.SaveCredentialPolicy(tightened); err != nil {
		t.Fatal(err)
	}
	if err := app.CreateAgentProfile(profile); err != errAgentProfilePolicy {
		t.Fatalf("creation with stale policy = %v", err)
	}
	if _, err := agentprofile.Load(profile.Name); err != agentprofile.ErrNotFound {
		t.Fatalf("denied creation changed local profiles: %v", err)
	}
	profile.Cap = tightened.Cap
	if err := app.CreateAgentProfile(profile); err != nil {
		t.Fatal(err)
	}
	if got, err := agentprofile.Load(profile.Name); err != nil || got.Cap != profile.Cap {
		t.Fatalf("stored corrected profile = %v, %v", got, err)
	}
}

func TestDesktopConnectCodexProfile(t *testing.T) {
	home := mcpConfigTestDir(t)
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", "")
	profile := agentprofile.Profile{Name: "workspace", Agent: agentprofile.AgentCodex, Credential: "api_key",
		Action: agentprofile.ActionModelsList, Cap: 2, Minutes: 5}
	if err := agentprofile.Create(profile); err != nil {
		t.Fatal(err)
	}
	app := newApp("unused", true)
	t.Cleanup(app.close)
	configDir := filepath.Join(home, ".codex")
	config := filepath.Join(configDir, "config.toml")
	executable, err := app.AgentExecutable()
	if err != nil {
		t.Fatal(err)
	}
	confirmed := false
	var dialogErr error
	app.vault = &vaultActions{confirm: func(title, message, action string) (bool, error) {
		if !strings.Contains(title, profile.Name) || !strings.Contains(message, "Codex CLI") ||
			!strings.Contains(message, config) || !strings.Contains(message, executable) ||
			strings.Contains(message, profile.Credential) || action != "Add MCP Entry" {
			t.Error("unexpected native confirmation")
		}
		return confirmed, dialogErr
	}}
	if added, err := app.ConnectAgentProfile(profile.Name); added || err != errAgentConnectCanceled {
		t.Fatalf("canceled connect = %v, %v", added, err)
	}
	dialogErr = errors.New("private dialog error")
	if added, err := app.ConnectAgentProfile(profile.Name); added || err != errAgentConnectDialog {
		t.Fatalf("dialog failure = %v, %v", added, err)
	}
	if _, err := os.Stat(configDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unconfirmed connect affected default directory: %v", err)
	}
	confirmed, dialogErr = true, nil
	if added, err := app.ConnectAgentProfile(profile.Name); !added || err != nil {
		t.Fatalf("confirmed connect = %v, %v", added, err)
	}
	info, err := os.Stat(configDir)
	if err != nil || info.Mode().Perm() != 0700 {
		t.Fatalf("default directory = %v, %v", info, err)
	}
	if added, err := app.ConnectAgentProfile(profile.Name); added || err != nil {
		t.Fatalf("repeated connect = %v, %v", added, err)
	}
	if app.selected != "" || app.owned != nil {
		t.Fatal("connect selected a broker")
	}
	override := mcpConfigTestDir(t)
	t.Setenv("CODEX_HOME", override)
	config = filepath.Join(override, "config.toml")
	if added, err := app.ConnectAgentProfile(profile.Name); !added || err != nil {
		t.Fatalf("connect with override = %v, %v", added, err)
	}
	t.Setenv("CODEX_HOME", "relative")
	if added, err := app.ConnectAgentProfile(profile.Name); added || err != errAgentConnectPath {
		t.Fatalf("connect with relative override = %v, %v", added, err)
	}
}

func TestDesktopConnectClaudeRechecksProfileGeneration(t *testing.T) {
	t.Setenv("HOME", mcpConfigTestDir(t))
	project := mcpConfigTestDir(t)
	config := filepath.Join(project, ".mcp.json")
	profile := agentprofile.Profile{Name: "workspace", Agent: agentprofile.AgentClaude, Credential: "api_key",
		Action: agentprofile.ActionModelsList, Cap: 2, Minutes: 5}
	if err := agentprofile.Create(profile); err != nil {
		t.Fatal(err)
	}
	app := newApp("unused", true)
	t.Cleanup(app.close)
	recreate := true
	app.vault = &vaultActions{confirm: func(_ string, message string, _ string) (bool, error) {
		if !strings.Contains(message, config) || !strings.Contains(message, "Claude Code") || !strings.Contains(message, "commit") {
			t.Error("unexpected Claude Code confirmation")
		}
		if recreate {
			if err := agentprofile.Delete(profile.Name); err != nil {
				t.Fatal(err)
			}
			if err := agentprofile.Create(profile); err != nil {
				t.Fatal(err)
			}
		}
		return true, nil
	}}
	app.chooseMCPProject = func() (string, error) { return "", nil }
	if added, err := app.ConnectAgentProfile(profile.Name); added || err != errAgentConnectCanceled {
		t.Fatalf("canceled project selection = %v, %v", added, err)
	}
	app.chooseMCPProject = func() (string, error) { return project, nil }
	if added, err := app.ConnectAgentProfile(profile.Name); added || err != errAgentConnectChanged {
		t.Fatalf("recreated profile connect = %v, %v", added, err)
	}
	if _, err := os.Stat(config); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale confirmation affected project configuration: %v", err)
	}
	recreate = false
	if added, err := app.ConnectAgentProfile(profile.Name); !added || err != nil {
		t.Fatalf("connect after fresh confirmation = %v, %v", added, err)
	}
}

func TestDesktopCheckCodexProfileWithoutVault(t *testing.T) {
	home := mcpConfigTestDir(t)
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", "")
	profile := agentprofile.Profile{Name: "workspace", Agent: agentprofile.AgentCodex, Credential: "api_key",
		Action: agentprofile.ActionModelsList, Cap: 2, Minutes: 5}
	if err := agentprofile.Create(profile); err != nil {
		t.Fatal(err)
	}
	app := newApp("unused", true)
	t.Cleanup(app.close)

	if status, err := app.CheckAgentProfile(profile.Name); status != "missing" || err != nil {
		t.Fatalf("check absent entry = %q, %v", status, err)
	}
	if _, err := os.Stat(filepath.Join(home, ".codex")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("check affected default directory: %v", err)
	}

	override := mcpConfigTestDir(t)
	t.Setenv("CODEX_HOME", override)
	config := filepath.Join(override, "config.toml")
	executable, err := app.AgentExecutable()
	if err != nil {
		t.Fatal(err)
	}
	content := fmt.Sprintf("[mcp_servers.workspace]\ncommand = %q\nargs = [\"agent\", \"profile\", \"workspace\"]\n", executable)
	if err := os.WriteFile(config, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	if status, err := app.CheckAgentProfile(profile.Name); status != "configured" || err != nil {
		t.Fatalf("check override = %q, %v", status, err)
	}
	if got, err := os.ReadFile(config); string(got) != content || err != nil {
		t.Fatalf("check changed config: %v", err)
	}

	t.Setenv("CODEX_HOME", "relative")
	if status, err := app.CheckAgentProfile(profile.Name); status != "" || err != errAgentConnectPath {
		t.Fatalf("check relative path = %q, %v", status, err)
	}
}

func TestDesktopCheckClaudeRechecksProfileAfterPicker(t *testing.T) {
	t.Setenv("HOME", mcpConfigTestDir(t))
	project := mcpConfigTestDir(t)
	profile := agentprofile.Profile{Name: "workspace", Agent: agentprofile.AgentClaude, Credential: "api_key",
		Action: agentprofile.ActionModelsList, Cap: 2, Minutes: 5}
	if err := agentprofile.Create(profile); err != nil {
		t.Fatal(err)
	}
	app := newApp("unused", true)
	t.Cleanup(app.close)
	app.chooseMCPProject = func() (string, error) { return "", nil }
	if status, err := app.CheckAgentProfile(profile.Name); status != "" || err != errAgentConnectCanceled {
		t.Fatalf("check canceled picker = %q, %v", status, err)
	}
	app.chooseMCPProject = func() (string, error) {
		if err := agentprofile.Delete(profile.Name); err != nil {
			t.Fatal(err)
		}
		if err := agentprofile.Create(profile); err != nil {
			t.Fatal(err)
		}
		return project, nil
	}
	if status, err := app.CheckAgentProfile(profile.Name); status != "" || err != errAgentConnectChanged {
		t.Fatalf("check recreated profile = %q, %v", status, err)
	}
	app.chooseMCPProject = func() (string, error) { return project, nil }
	if status, err := app.CheckAgentProfile(profile.Name); status != "missing" || err != nil {
		t.Fatalf("check chosen project = %q, %v", status, err)
	}
	if _, err := os.Stat(filepath.Join(project, ".mcp.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("check affected project config: %v", err)
	}
}

func mcpConfigTestDir(t *testing.T) string {
	t.Helper()
	// macOS exposes the temporary directory under the /var symlink.
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}
