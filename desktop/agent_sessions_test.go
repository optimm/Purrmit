//go:build (darwin && !ios) || (linux && !android)

package main

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/optimm/Purrmit/internal/agentactivity"
	"github.com/optimm/Purrmit/internal/agentprofile"
)

func TestDesktopAgentSessions(t *testing.T) {
	t.Run("Codex", func(t *testing.T) {
		testDesktopAgentSessions(t, agentprofile.AgentCodex, "Codex profile workspace")
	})
	t.Run("Claude Code", func(t *testing.T) {
		testDesktopAgentSessions(t, agentprofile.AgentClaude, "Claude Code profile workspace")
	})
}

func testDesktopAgentSessions(t *testing.T, agent, label string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	app := newApp("unused", true)
	t.Cleanup(app.close)
	if sessions, err := app.ListAgentSessions(); err != nil || sessions == nil || len(sessions) != 0 {
		t.Fatalf("initial list = %v, %v", sessions, err)
	}
	id, err := agentactivity.Start(agentactivity.Session{
		Agent: agent, Profile: "workspace", Credential: "api_key", Action: "api.read",
		Method: "HEAD", Cap: 2, ExpiresAt: time.Now().Add(time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := app.RevokeAgentSession(id); err != errAgentActivity {
		t.Fatalf("unconfigured revoke = %v", err)
	}
	confirmed := false
	var confirmErr error
	var prompts int
	app.vault = &vaultActions{confirm: func(title, message, action string) (bool, error) {
		prompts++
		if !strings.Contains(title, id[len(id)-8:]) || strings.Contains(title, id) || action != "Revoke Session" {
			t.Errorf("unexpected native confirmation title %q and action %q", title, action)
		}
		for _, phrase := range []string{label, "Credential api_key", "Action HEAD api.read", "blocks future attempts", "already received"} {
			if !strings.Contains(message, phrase) {
				t.Errorf("native confirmation omitted %q", phrase)
			}
		}
		return confirmed, confirmErr
	}}
	if err := app.RevokeAgentSession("../invalid"); err != errAgentSessionID || prompts != 0 {
		t.Fatalf("invalid revoke = %v after %d prompts", err, prompts)
	}
	if err := app.RevokeAgentSession(id); err != errAgentSessionCanceled {
		t.Fatalf("canceled revoke = %v", err)
	}
	confirmed, confirmErr = true, errors.New("private native dialog error")
	if err := app.RevokeAgentSession(id); err != errAgentSessionDialog {
		t.Fatalf("failed dialog = %v", err)
	}
	if err := agentactivity.Check(id); err != nil {
		t.Fatalf("unconfirmed revocation affected session: %v", err)
	}
	confirmErr = nil
	if err := app.RevokeAgentSession(id); err != nil {
		t.Fatal(err)
	}
	if sessions, err := app.ListAgentSessions(); err != nil || len(sessions) != 1 || sessions[0].Status != agentactivity.StatusRevoked {
		t.Fatalf("list after revoke = %v, %v", sessions, err)
	}
	if err := app.RevokeAgentSession(id); err != errAgentSessionInactive || prompts != 3 {
		t.Fatalf("repeated revoke = %v after %d prompts", err, prompts)
	}
	if app.selected != "" || app.owned != nil {
		t.Fatal("agent session actions selected a broker")
	}
}
