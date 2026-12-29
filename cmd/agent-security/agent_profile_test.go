package main

import (
	"bytes"
	"context"
	"io"
	"io/fs"
	"strings"
	"testing"
	"time"

	"agent-security/internal/agentprofile"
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
	verified := func() bool { return true }
	for _, args := range [][]string{
		nil, {"--help"}, {"pilot", "--cap", "10"}, {"pilot", "--duration", "15m"},
		{"pilot", "--credential", "other"}, {"pilot", "--action", "other"}, {"pilot", "--agent", "other"},
	} {
		if _, err := loadProfileGrant(args, load, verified); err == nil {
			t.Errorf("accepted %q", args)
		}
	}
	if _, err := loadProfileGrant([]string{"pilot"}, load, func() bool { return false }); err == nil || loads != 0 {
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

func TestBindCodexLauncher(t *testing.T) {
	parent := 42
	getParent := func() int { return parent }
	var verifyCalls int
	verify := bindCodexLauncher(getParent, func(pid int) bool {
		verifyCalls++
		if pid != 42 {
			t.Errorf("verified unexpected PID %d", pid)
		}
		return true
	})
	if !verify() {
		t.Fatal("initial direct parent should verify")
	}
	parent = 43
	if verify() || verifyCalls != 1 {
		t.Fatal("reparented process was checked as the original launcher")
	}
	parent = 42
	verify = bindCodexLauncher(getParent, func(int) bool {
		parent = 1
		return true
	})
	if verify() {
		t.Fatal("launcher that exited during verification was accepted")
	}
}

func TestProfileSessionRevalidatesLauncherAndScope(t *testing.T) {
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
			verify := func() bool { return stage != tc.staleStage || tc.wantReason != "launcher_unverified" }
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
			err = serveModelSession(context.Background(), grant, input, out, &audit, func(context.Context, modelGrant) bool {
				approvals++
				stage = "after approval"
				return !tc.denyApproval
			}, func(name string) (modelLister, error) {
				opens++
				stage = "after open"
				if name != profile.Credential {
					t.Errorf("opened unapproved credential %q", name)
				}
				return modelListerFixture{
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
