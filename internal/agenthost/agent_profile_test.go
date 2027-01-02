package agenthost

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"strings"
	"testing"
	"time"

	"github.com/optimm/Purrmit/internal/agentactivity"
	"github.com/optimm/Purrmit/internal/agentprofile"
)

func TestLoadProfileGrant(t *testing.T) {
	profile := agentprofile.Profile{Name: "pilot", Agent: "codex", Credential: "dedicated", Action: "openai.models.list", Cap: 2, Minutes: 5}
	var loads int
	load := func(name string) (agentprofile.Profile, error) {
		loads++
		if name != profile.Name {
			t.Errorf("loaded profile %q", name)
		}
		return profile, nil
	}
	verified := func(agent string) bool { return agent == agentprofile.AgentCodex }
	for _, args := range [][]string{
		nil, {"--help"}, {"pilot", "--cap", "10"}, {"pilot", "--duration", "15m"},
		{"pilot", "--credential", "other"}, {"pilot", "--action", "other"}, {"pilot", "--agent", "other"},
	} {
		if _, err := loadProfileGrant(args, load, verified); err == nil {
			t.Errorf("accepted %q", args)
		}
	}
	if _, err := loadProfileGrant([]string{"pilot"}, load, func(string) bool { return false }); err == nil || loads != 0 {
		t.Fatalf("unverified launcher reached profile loading, loads=%d err=%v", loads, err)
	}
	grant, err := loadProfileGrant([]string{"pilot"}, load, verified)
	if err != nil || grant.name != "dedicated" || grant.cap != 2 || grant.duration != 5*time.Minute {
		t.Fatalf("grant %+v, err %v", grant, err)
	}
	prompt := grant.approvalMessage()
	for _, phrase := range []string{"Agent profile: pilot", "OpenAI Codex CLI (direct parent)", "dedicated", "openai.models.list", "https://api.openai.com/v1/models", "up to 2 time(s) within 5m0s", "model IDs"} {
		if !strings.Contains(prompt, phrase) {
			t.Errorf("missing %q in approval prompt", phrase)
		}
	}
	for _, invalid := range []agentprofile.Profile{
		{Name: "pilot", Agent: "other", Credential: "dedicated", Action: "openai.models.list", Cap: 2, Minutes: 5},
		{Name: "pilot", Agent: "codex", Credential: "dedicated", Action: "openai.responses.create", Cap: 2, Minutes: 5},
		{Name: "pilot", Agent: "codex", Credential: "dedicated", Action: "openai.models.list", Cap: 11, Minutes: 5},
		{Name: "pilot", Agent: "codex", Credential: "dedicated", Action: "openai.models.list", Cap: 2, Minutes: 16},
	} {
		profile = invalid
		if _, err := loadProfileGrant([]string{"pilot"}, load, verified); err == nil {
			t.Errorf("accepted widened profile %+v", profile)
		}
	}
}

func TestBindLauncher(t *testing.T) {
	parent := 42
	getParent := func() int { return parent }
	var verifyCalls int
	verify := bindLauncher(getParent, func(pid int, agent string) bool {
		verifyCalls++
		if pid != 42 || agent != agentprofile.AgentClaude {
			t.Errorf("verified unexpected PID %d for %q", pid, agent)
		}
		return true
	})
	if !verify(agentprofile.AgentClaude) {
		t.Fatal("initial direct parent should verify")
	}
	parent = 43
	if verify(agentprofile.AgentClaude) || verifyCalls != 1 {
		t.Fatal("reparented process was checked as the original launcher")
	}
	parent = 42
	verify = bindLauncher(getParent, func(int, string) bool {
		parent = 1
		return true
	})
	if verify(agentprofile.AgentClaude) {
		t.Fatal("launcher that exited during verification was accepted")
	}
}

func TestManagedProfileRequiresMatchingLauncher(t *testing.T) {
	for _, profileAgent := range []string{agentprofile.AgentCodex, agentprofile.AgentClaude} {
		t.Run(profileAgent, func(t *testing.T) {
			profile := agentprofile.Profile{Name: "pilot", Agent: profileAgent, Credential: "dedicated",
				Action: agentprofile.ActionModelsList, Cap: 2, Minutes: 5}
			load := func(string) (agentprofile.Profile, error) { return profile, nil }
			otherAgent := agentprofile.AgentCodex
			if profileAgent == otherAgent {
				otherAgent = agentprofile.AgentClaude
			}
			launcher := otherAgent
			verify := bindLauncher(func() int { return 42 }, func(_ int, agent string) bool { return launcher == agent })
			if _, err := loadProfileGrant([]string{profile.Name}, load, verify); err == nil {
				t.Fatal("accepted the other supported agent as direct parent")
			}
			launcher = profileAgent
			grant, err := loadProfileGrant([]string{profile.Name}, load, verify)
			if err != nil {
				t.Fatal(err)
			}
			launcher = otherAgent
			// A claimed identity in the stdio handshake cannot replace the signed parent identity.
			handshake := strings.Replace(modelHandshake, `"name":"fixture"`, `"name":"`+profileAgent+`"`, 1)
			var approvals, opens int
			out := &modelOutput{}
			err = serveAgentSession(context.Background(), grant, noCredentialPolicy, io.NopCloser(strings.NewReader(handshake+modelCall(2))), out, io.Discard,
				func(context.Context, agentGrant) bool { approvals++; return true }, nil,
				func(agentGrant) (actionReader, error) { opens++; return nil, nil })
			if err != nil || approvals != 0 || opens != 0 || !strings.Contains(out.String(), "launcher_unverified") {
				t.Fatalf("changed launcher was not rejected before approval: err=%v, approvals=%d, opens=%d, output=%s", err, approvals, opens, out)
			}
		})
	}
}

func TestAPIProfileSession(t *testing.T) {
	const endpoint = "https://api.example.com/v1/status"
	const field = "service_state"
	const result = "fixture-service-ready"
	profile := agentprofile.Profile{
		Name: "api-pilot", Agent: agentprofile.AgentClaude, Credential: "api-key", Action: agentprofile.ActionAPIRead,
		Method: "GET", Endpoint: endpoint, Field: field, Cap: 1, Minutes: 5,
	}
	for _, tc := range []struct {
		name, reason         string
		wantOpens, wantReads int
		wantResult           bool
	}{
		{name: "approved", reason: "cap_exhausted", wantOpens: 1, wantReads: 1, wantResult: true},
		{name: "cancelled", reason: "approval_denied"},
		{name: "endpoint changed during approval", reason: "profile_changed"},
		{name: "field changed during request", reason: "profile_changed", wantOpens: 1, wantReads: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			current := profile
			load := func(string) (agentprofile.Profile, error) { return current, nil }
			verify := func(agent string) bool { return agent == profile.Agent }
			for _, args := range [][]string{
				{"api-pilot", "--method", "HEAD"}, {"api-pilot", "--url", endpoint}, {"api-pilot", "--field", field},
			} {
				if _, err := loadProfileGrant(args, load, verify); err == nil {
					t.Fatal("accepted profile mode override")
				}
			}
			if _, err := parseModelGrant([]string{"api", "api-key", "--cap", "1", "--duration", "5m"}); err == nil {
				t.Fatal("accepted manual API mode")
			}
			grant, err := loadProfileGrant([]string{profile.Name}, load, verify)
			if err != nil {
				t.Fatal(err)
			}
			var approvals, opens, reads, closes int
			handshake := strings.Replace(modelHandshake, `"name":"fixture"`, `"name":"claude-code"`, 1)
			calls := strings.ReplaceAll(modelCall(2)+modelCall(3), agentprofile.ActionModelsList, agentprofile.ActionAPIRead)
			in := io.NopCloser(strings.NewReader(handshake + calls))
			out := &modelOutput{}
			var audit bytes.Buffer
			err = serveAgentSession(context.Background(), grant, noCredentialPolicy, in, out, &audit, func(_ context.Context, got agentGrant) bool {
				approvals++
				prompt := got.approvalMessage()
				for _, phrase := range []string{profile.Name, "Anthropic Claude Code (direct parent)", profile.Credential,
					"up to 1 time(s) within 5m0s", "GET " + endpoint, "HTTP status code", field, "send this key to the server"} {
					if !strings.Contains(prompt, phrase) {
						t.Errorf("approval prompt omitted %q", phrase)
					}
				}
				if tc.name == "endpoint changed during approval" {
					current.Endpoint = "https://api.example.com/v2/status"
				}
				return tc.name != "cancelled"
			}, nil, func(got agentGrant) (actionReader, error) {
				opens++
				if got != grant || approvals != 1 {
					t.Errorf("credential opened without the approved profile")
				}
				return actionReaderFixture{
					list: func(context.Context) ([]string, error) {
						reads++
						if tc.name == "field changed during request" {
							current.Field = "other_field"
						}
						return []string{"200", result}, nil
					},
					close: func() { closes++ },
				}, nil
			})
			if err != nil || approvals != 1 || opens != tc.wantOpens || reads != tc.wantReads || closes != opens {
				t.Fatalf("session err=%v, approvals=%d, opens=%d, reads=%d, closes=%d", err, approvals, opens, reads, closes)
			}
			if !strings.Contains(out.String(), tc.reason) || !strings.Contains(audit.String(), "action=api.read decision=denied reason="+tc.reason) {
				t.Fatalf("expected denial %s, got output %s and audit %s", tc.reason, out, &audit)
			}
			if strings.Contains(out.String(), result) != tc.wantResult {
				t.Errorf("unexpected result data in %s", out)
			}
			for _, private := range []string{profile.Credential, endpoint, field, result} {
				if strings.Contains(audit.String(), private) {
					t.Fatal("audit exposed scope or upstream data")
				}
			}
			sessions, err := agentactivity.List()
			if err != nil {
				t.Fatal(err)
			}
			if tc.name == "cancelled" {
				if len(sessions) != 0 {
					t.Fatal("rejected approval created a session")
				}
				return
			}
			if len(sessions) != 1 || sessions[0].Profile != profile.Name || sessions[0].Agent != profile.Agent ||
				sessions[0].Action != agentprofile.ActionAPIRead || sessions[0].Method != profile.Method || sessions[0].Attempts != tc.wantReads {
				t.Fatalf("unexpected API session activity: %+v", sessions)
			}
			activity, err := json.Marshal(sessions)
			if err != nil {
				t.Fatal(err)
			}
			for _, private := range []string{endpoint, field, result} {
				if strings.Contains(string(activity), private) {
					t.Fatal("activity exposed private scope or upstream data")
				}
			}
		})
	}
}

func TestProfileSessionRevalidatesLauncherAndScope(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, tc := range []struct {
		name           string
		staleStage     string
		denyApproval   bool
		wantReason     string
		wantApprovals  int
		wantOpens      int
		wantDispatches int
	}{
		{name: "approved up to cap", wantReason: "cap_exhausted", wantApprovals: 1, wantOpens: 1, wantDispatches: 2},
		{name: "explicit approval denied", denyApproval: true, wantReason: "approval_denied", wantApprovals: 1},
		{name: "wrong launcher before prompt", staleStage: "before prompt", wantReason: "launcher_unverified"},
		{name: "wrong launcher after native approval", staleStage: "after approval", wantReason: "launcher_unverified", wantApprovals: 1},
		{name: "changed while awaiting approval", staleStage: "after approval", wantReason: "profile_changed", wantApprovals: 1},
		{name: "deleted during credential access", staleStage: "after open", wantReason: "profile_unavailable", wantApprovals: 1, wantOpens: 1},
		{name: "changed between calls", staleStage: "after dispatch", wantReason: "profile_changed", wantApprovals: 1, wantOpens: 1, wantDispatches: 1},
		{name: "deleted between calls", staleStage: "after dispatch", wantReason: "profile_unavailable", wantApprovals: 1, wantOpens: 1, wantDispatches: 1},
		{name: "lost launcher between calls", staleStage: "after dispatch", wantReason: "launcher_unverified", wantApprovals: 1, wantOpens: 1, wantDispatches: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			profile := agentprofile.Profile{Name: "pilot", Agent: "codex", Credential: "dedicated", Action: "openai.models.list", Cap: 2, Minutes: 5}
			stage := "startup"
			verify := func(agent string) bool {
				return agent == profile.Agent && (stage != tc.staleStage || tc.wantReason != "launcher_unverified")
			}
			load := func(string) (agentprofile.Profile, error) {
				current := profile
				if stage == tc.staleStage {
					switch tc.wantReason {
					case "profile_unavailable":
						return agentprofile.Profile{}, fs.ErrNotExist
					case "profile_changed":
						current.Cap++
					}
				}
				return current, nil
			}
			grant, err := loadProfileGrant([]string{profile.Name}, load, verify)
			if err != nil {
				t.Fatal(err)
			}
			stage = "before prompt"
			var approvals, opens, dispatches, closes int
			out := &modelOutput{}
			var audit bytes.Buffer
			handshake := strings.Replace(modelHandshake, `"name":"fixture"`, `"name":"codex"`, 1)
			input := io.NopCloser(strings.NewReader(handshake + modelCall(2) + modelCall(3) + modelCall(4)))
			err = serveAgentSession(context.Background(), grant, noCredentialPolicy, input, out, &audit, func(context.Context, agentGrant) bool {
				approvals++
				stage = "after approval"
				return !tc.denyApproval
			}, nil, func(got agentGrant) (actionReader, error) {
				opens++
				stage = "after open"
				if got.name != profile.Credential {
					t.Errorf("opened unapproved credential %q", got.name)
				}
				return actionReaderFixture{
					list: func(context.Context) ([]string, error) {
						dispatches++
						stage = "after dispatch"
						return []string{"fixture-model"}, nil
					},
					close: func() { closes++ },
				}, nil
			})
			if err != nil || approvals != tc.wantApprovals || opens != tc.wantOpens || dispatches != tc.wantDispatches || closes != opens {
				t.Fatalf("err %v, approvals %d, opens %d, dispatches %d, closes %d", err, approvals, opens, dispatches, closes)
			}
			if !strings.Contains(out.String(), tc.wantReason) || !strings.Contains(audit.String(), "reason="+tc.wantReason) {
				t.Errorf("expected %q, got output %s and audit %s", tc.wantReason, out, &audit)
			}
		})
	}
}

func TestManagedTouchIDApproval(t *testing.T) {
	for _, tc := range []struct {
		name, mode, wantDenial string
		api                    bool
		wantAuthentications    int
	}{
		{name: "models with Touch ID", wantAuthentications: 1},
		{name: "API with Touch ID", api: true, wantAuthentications: 1},
		{name: "legacy profile", mode: "legacy"},
		{name: "scope rejected", mode: "scope rejected", wantDenial: "approval_denied"},
		{name: "unavailable", mode: "unavailable", wantDenial: "approval_denied"},
		{name: "authentication rejected", mode: "rejected", wantDenial: "approval_denied", wantAuthentications: 1},
		{name: "authentication interrupted", mode: "interrupted", wantDenial: "approval_denied", wantAuthentications: 1},
		{name: "profile changed during authentication", mode: "changed", wantDenial: "profile_changed", wantAuthentications: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			current := agentprofile.Profile{Name: "pilot", Agent: agentprofile.AgentCodex, Credential: "dedicated",
				Action: agentprofile.ActionModelsList, Cap: 2, Minutes: 5, RequireTouchID: tc.mode != "legacy"}
			if tc.api {
				current.Agent, current.Action = agentprofile.AgentClaude, agentprofile.ActionAPIRead
				current.Method, current.Endpoint = "GET", "https://api.example.com/v1/status"
			}
			grant, err := loadProfileGrant([]string{current.Name},
				func(string) (agentprofile.Profile, error) { return current, nil },
				func(agent string) bool { return agent == current.Agent })
			if err != nil {
				t.Fatal(err)
			}
			ctx, stop := context.WithCancel(context.Background())
			defer stop()
			var approvals, authentications, opens, reads int
			approve := func(_ context.Context, grant agentGrant) bool {
				approvals++
				if strings.Contains(grant.approvalMessage(), "Touch ID is required") != current.RequireTouchID {
					t.Error("native scope prompt did not reflect the Touch ID setting")
				}
				return tc.mode != "scope rejected"
			}
			authenticate := func(ctx context.Context, name string) bool {
				authentications++
				deadline, bounded := ctx.Deadline()
				if name != current.Name || approvals != 1 || opens != 0 || !bounded || time.Until(deadline) > 30*time.Second {
					t.Error("Touch ID did not follow the approved scope with the expected profile and deadline")
				}
				if sessions, err := agentactivity.List(); err != nil || len(sessions) != 0 {
					t.Errorf("session started before Touch ID completed: %+v, %v", sessions, err)
				}
				switch tc.mode {
				case "interrupted":
					stop()
				case "changed":
					current.RequireTouchID = false
				}
				return tc.mode != "rejected"
			}
			if tc.mode == "unavailable" {
				authenticate = nil
			}
			open := func(agentGrant) (actionReader, error) {
				opens++
				return actionReaderFixture{
					list:  func(context.Context) ([]string, error) { reads++; return []string{"200"}, nil },
					close: func() {},
				}, nil
			}
			calls := strings.ReplaceAll(modelCall(2)+modelCall(3), agentprofile.ActionModelsList, current.Action)
			out := &modelOutput{}
			var audit bytes.Buffer
			err = serveAgentSession(ctx, grant, noCredentialPolicy, io.NopCloser(strings.NewReader(modelHandshake+calls)), out, &audit, approve, authenticate, open)
			if err != nil || approvals != 1 || authentications != tc.wantAuthentications {
				t.Fatalf("session error=%v, scope approvals=%d, Touch ID attempts=%d", err, approvals, authentications)
			}
			sessions, err := agentactivity.List()
			if err != nil {
				t.Fatal(err)
			}
			if tc.wantDenial == "" {
				if opens != 1 || reads != 2 || len(sessions) != 1 || strings.Count(out.String(), `"decision":"allowed"`) != 2 {
					t.Fatalf("approved session opened=%d, read=%d, sessions=%d, response=%s", opens, reads, len(sessions), out)
				}
			} else if opens != 0 || reads != 0 || len(sessions) != 0 || !strings.Contains(audit.String(), "reason="+tc.wantDenial) {
				t.Fatalf("denied session opened=%d, read=%d, sessions=%d, audit=%s", opens, reads, len(sessions), &audit)
			}
		})
	}
}

func TestTouchIDRejectsSuccessAfterDeadline(t *testing.T) {
	ctx, stop := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer stop()
	session := agentSession{
		grant: agentGrant{profile: &verifiedProfile{snapshot: agentprofile.Profile{Name: "pilot", RequireTouchID: true}}},
		authenticate: func(ctx context.Context, _ string) bool {
			<-ctx.Done()
			return true
		},
	}
	if session.confirmTouchID(ctx) {
		t.Fatal("accepted a successful result after the authentication deadline")
	}
}
