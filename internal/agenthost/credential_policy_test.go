package agenthost

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/optimm/Purrmit/internal/agentactivity"
	"github.com/optimm/Purrmit/internal/agentprofile"
	"github.com/optimm/Purrmit/internal/credentialpolicy"
)

func noCredentialPolicy(string) (*credentialpolicy.Policy, error) { return nil, nil }

func TestCredentialPolicyScope(t *testing.T) {
	for _, tc := range []struct {
		name           string
		policyAgent    string
		profileAgent   string
		policyAction   string
		cap, minutes   int
		policyTouchID  bool
		profileTouchID bool
		allowed        bool
	}{
		{name: "exact scope", policyAgent: "codex", profileAgent: "codex", cap: 2, minutes: 5, allowed: true},
		{name: "either verified launcher", policyAgent: "either", profileAgent: "claude", cap: 3, minutes: 10, allowed: true},
		{name: "wrong agent", policyAgent: "claude", profileAgent: "codex", cap: 2, minutes: 5},
		{name: "blocked", policyAgent: "blocked", profileAgent: "codex", cap: 2, minutes: 5},
		{name: "wrong action", policyAgent: "codex", profileAgent: "codex", policyAction: "api.read", cap: 2, minutes: 5},
		{name: "cap too large", policyAgent: "codex", profileAgent: "codex", cap: 1, minutes: 5},
		{name: "duration too long", policyAgent: "codex", profileAgent: "codex", cap: 2, minutes: 4},
		{name: "Touch ID required", policyAgent: "codex", profileAgent: "codex", cap: 2, minutes: 5, policyTouchID: true},
		{name: "Touch ID configured", policyAgent: "codex", profileAgent: "codex", cap: 2, minutes: 5, policyTouchID: true, profileTouchID: true, allowed: true},
		{name: "manual blocked", policyAgent: "either", cap: 2, minutes: 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			grant := agentGrant{name: "key", cap: 2, duration: 5 * time.Minute}
			if tc.profileAgent != "" {
				profile := agentprofile.Profile{Name: "pilot", Credential: grant.name, Agent: tc.profileAgent,
					Action: agentprofile.ActionModelsList, Cap: grant.cap, Minutes: 5, RequireTouchID: tc.profileTouchID}
				grant.profile = &verifiedProfile{snapshot: profile}
			}
			policy := credentialpolicy.Policy{Credential: grant.name, Agent: tc.policyAgent, Action: tc.policyAction,
				Cap: tc.cap, Minutes: tc.minutes, RequireTouchID: tc.policyTouchID}
			if policy.Action == "" {
				policy.Action = agentprofile.ActionModelsList
			}
			if got := grant.matchesPolicy(&policy); got != tc.allowed {
				t.Fatalf("policy allowed=%t, want %t", got, tc.allowed)
			}
		})
	}
}

type policyTestOutput struct {
	modelOutput
	onResult func()
}

func (out *policyTestOutput) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte("fixture-result")) {
		out.onResult()
	}
	return out.modelOutput.Write(p)
}

func TestCredentialPolicySession(t *testing.T) {
	const reason = agentactivity.ReasonPolicyDenied
	const privateError = "fixture-private-policy-error"
	for _, tc := range []struct {
		name, stage, action   string
		wantApprovals, reads  int
		wantResult, wantError bool
		wantStatus            string
	}{
		{name: "manual session", stage: "manual"},
		{name: "read error", stage: "before approval", wantError: true},
		{name: "tightened during approval", stage: "approval", wantApprovals: 1},
		{name: "tightened between requests", stage: "response", wantApprovals: 1, reads: 1, wantResult: true, wantStatus: agentactivity.StatusClosed},
		{name: "tightened during models request", stage: "request", wantApprovals: 1, reads: 1, wantStatus: agentactivity.StatusDenied},
		{name: "tightened during API request", stage: "request", action: agentprofile.ActionAPIRead, wantApprovals: 1, reads: 1, wantStatus: agentactivity.StatusDenied},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			profile := agentprofile.Profile{Name: "pilot", Credential: "key", Agent: agentprofile.AgentCodex,
				Action: agentprofile.ActionModelsList, Cap: 2, Minutes: 5}
			if tc.action == agentprofile.ActionAPIRead {
				profile.Action, profile.Method, profile.Endpoint = tc.action, "GET", "https://api.example.com/v1/status"
				profile.Field = "state"
			}
			grant := agentGrant{name: profile.Credential, cap: profile.Cap, duration: 5 * time.Minute}
			if tc.stage != "manual" {
				var err error
				grant, err = loadProfileGrant([]string{profile.Name},
					func(string) (agentprofile.Profile, error) { return profile, nil },
					func(agent string) bool { return agent == profile.Agent })
				if err != nil {
					t.Fatal(err)
				}
			}
			policy := credentialpolicy.Policy{Credential: grant.name, Agent: credentialpolicy.AgentEither,
				Action: profile.Action, Cap: profile.Cap, Minutes: profile.Minutes}
			tighten := func() { policy.Cap-- }
			load := func(name string) (*credentialpolicy.Policy, error) {
				if name != grant.name {
					t.Errorf("policy checked for %q, want %q", name, grant.name)
				}
				if tc.wantError {
					return nil, errors.New(privateError)
				}
				return &policy, nil
			}
			approvals, opens, reads, closes := 0, 0, 0, 0
			approve := func(context.Context, agentGrant) bool {
				approvals++
				if tc.stage == "approval" {
					tighten()
				}
				return true
			}
			open := func(agentGrant) (actionReader, error) {
				opens++
				return actionReaderFixture{
					list: func(context.Context) ([]string, error) {
						reads++
						if tc.stage == "request" {
							tighten()
						}
						if profile.Action == agentprofile.ActionAPIRead {
							return []string{"200", "fixture-result"}, nil
						}
						return []string{"fixture-result"}, nil
					},
					close: func() { closes++ },
				}, nil
			}
			out := &policyTestOutput{onResult: func() {
				if tc.stage == "response" {
					tighten()
				}
			}}
			var audit bytes.Buffer
			calls := strings.ReplaceAll(modelCall(2)+modelCall(3), agentprofile.ActionModelsList, profile.Action)
			in := io.NopCloser(strings.NewReader(modelHandshake + calls))
			err := serveAgentSession(context.Background(), grant, load, in, out, &audit, approve, nil, open)
			if err != nil || approvals != tc.wantApprovals || opens != tc.reads || reads != tc.reads || closes != opens {
				t.Fatalf("err=%v approvals=%d opens=%d reads=%d closes=%d", err, approvals, opens, reads, closes)
			}
			if !strings.Contains(out.String(), reason) || !strings.Contains(audit.String(), "decision=denied reason="+reason) ||
				strings.Contains(out.String()+audit.String(), privateError) || strings.Contains(out.String(), "fixture-result") != tc.wantResult {
				t.Fatalf("unexpected MCP result or audit: %s %s", out.String(), audit.String())
			}
			sessions, err := agentactivity.List()
			if err != nil {
				t.Fatal(err)
			}
			if tc.wantStatus == "" {
				if len(sessions) != 0 {
					t.Fatalf("unexpected activity: %+v", sessions)
				}
				return
			}
			if len(sessions) != 1 || sessions[0].Status != tc.wantStatus || sessions[0].Attempts != tc.reads ||
				sessions[0].Events[len(sessions[0].Events)-1].Reason != reason {
				t.Fatalf("unexpected activity: %+v", sessions)
			}
		})
	}
}
