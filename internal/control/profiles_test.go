//go:build cgo && unix

package control

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/optimm/Purrmit/internal/github"
	"github.com/optimm/Purrmit/internal/plan"
)

func TestProfilesPersistWithinWorkspace(t *testing.T) {
	dir := t.TempDir()
	// These values were recorded before the profile fields were added.
	const legacyState = `{"State":{"Schema":1,"Human":"uid-501","Resource":{"Repo":"acme/widget","PR":42},"HighWater":0,"Approved":{"Version":0,"Digest":""},"Issuing":{"Version":0,"Digest":""}},"Checksum":[162,163,240,7,45,152,183,196,105,55,100,61,29,23,232,92,100,245,233,143,99,164,52,12,71,208,117,94,24,31,145,40]}`
	const legacyDigest = "22fbeaa47ac8db10f555c5f718852cfbe72be7e6ff022699c7dd75641d95181f"
	if err := os.WriteFile(filepath.Join(dir, stateFile), []byte(legacyState), 0o600); err != nil {
		t.Fatal(err)
	}
	s := openService(t, dir, clockTime)
	if view := snapshot(t, s); view.Credential != "offline" || view.Profiles == nil || len(view.Profiles) != 0 {
		t.Fatalf("unexpected empty profile overview: %+v", view)
	}
	legacy := send(t, s, previewReq(false)).Preview
	if legacy.Digest != legacyDigest {
		t.Fatalf("manual plan digest = %q, want %q", legacy.Digest, legacyDigest)
	}
	legacyReceipt := send(t, s, decisionReq(OpApprove, legacy)).Receipt
	s = openService(t, dir, clockTime)
	if saved := send(t, s, Request{Op: OpReceipt, GrantID: legacyReceipt.RootGrantID}); saved.Receipt.Digest != legacy.Digest {
		t.Fatalf("legacy approval lost its digest: %+v", saved)
	}

	var profiles []Profile
	for i := profileLimit - 1; i >= 0; i-- {
		profile := Profile{Name: fmt.Sprintf("profile-%02d-%s", i, strings.Repeat("a", 21)), Cap: maxCap, Minutes: int(maxDuration / time.Minute), Credential: "offline", HumanOnly: i%2 == 0, Checks: i%3 == 0}
		profiles = append([]Profile{profile}, profiles...)
		created := send(t, s, Request{Op: OpCreateProfile, Profile: &profile}).Overview
		if !slices.Equal(created.Profiles, profiles) {
			t.Fatalf("created profiles = %+v, want %+v", created.Profiles, profiles)
		}
		created.Profiles[0].Cap++
	}
	denied(t, s, Request{Op: OpCreateProfile, Profile: &Profile{Name: "overflow", Cap: 1, Minutes: 1, Credential: "offline"}}, errPolicy)
	s = openService(t, dir, clockTime)
	if view := snapshot(t, s); !slices.Equal(view.Profiles, profiles) {
		t.Fatalf("restored profiles = %+v, want %+v", view.Profiles, profiles)
	}
	if other := snapshot(t, openService(t, t.TempDir(), clockTime)); len(other.Profiles) != 0 {
		t.Fatalf("another workspace inherited profiles: %+v", other.Profiles)
	}
	deleted := send(t, s, Request{Op: OpDeleteProfile, ProfileName: profiles[0].Name}).Overview
	s = openService(t, dir, clockTime)
	if !slices.Equal(deleted.Profiles, profiles[1:]) || !slices.Equal(snapshot(t, s).Profiles, profiles[1:]) {
		t.Fatal("profile deletion was not durable")
	}
}

func TestProfilesRejectInvalidCredentialAndPreviewScope(t *testing.T) {
	s, err := NewWithGitHubApp(t.TempDir(), human, resource, clockTime, github.AppConfig{AppID: 9007199254740993, InstallationID: 2, RepositoryID: 3})
	if err != nil {
		t.Fatal(err)
	}
	const credential = "9007199254740993"
	if view := snapshot(t, s); view.Credential != credential {
		t.Fatalf("credential = %q, want %q", view.Credential, credential)
	}
	profile := Profile{Name: "human-read", HumanOnly: true, Minutes: 2, Cap: 3, Credential: credential}
	for _, test := range []struct {
		change func(*Profile)
		want   error
	}{
		{func(p *Profile) { p.Credential = "offline" }, errPolicy},
		{func(p *Profile) { p.Credential = "0" + credential }, errPolicy},
		{func(p *Profile) { p.Credential = "9007199254740992" }, errPolicy},
		{func(p *Profile) { p.Name = "../human" }, errInvalidRequest},
		{func(p *Profile) { p.Name = "a" + strings.Repeat("b", 32) }, errInvalidRequest},
		{func(p *Profile) { p.Name = "1profile" }, errInvalidRequest},
		{func(p *Profile) { p.Minutes = 0 }, errPolicy},
		{func(p *Profile) { p.Minutes = int(maxDuration/time.Minute) + 1 }, errPolicy},
		{func(p *Profile) { p.Cap = maxCap + 1 }, errPolicy},
	} {
		invalid := profile
		test.change(&invalid)
		denied(t, s, Request{Op: OpCreateProfile, Profile: &invalid}, test.want)
	}
	denied(t, s, Request{Op: OpCreateProfile, Profile: &profile, ProfileName: profile.Name}, errInvalidRequest)
	send(t, s, Request{Op: OpCreateProfile, Profile: &profile})
	denied(t, s, Request{Op: OpCreateProfile, Profile: &profile}, errPolicy)
	denied(t, s, Request{Op: OpDeleteProfile, ProfileName: "unknown"}, errPolicy)
	for _, change := range []func(*Request){
		func(r *Request) { r.HumanOnly = false },
		func(r *Request) { r.Checks = true },
		func(r *Request) { r.Cap++ },
		func(r *Request) { r.Duration++ },
		func(r *Request) { r.Repo = "acme/other" },
		func(r *Request) { r.PR++ },
		func(r *Request) { r.ProfileName = "unknown" },
	} {
		req := Request{Op: OpPreview, Repo: resource.Repo, PR: resource.PR, ProfileName: profile.Name, Duration: 2 * time.Minute, Cap: 3, HumanOnly: true}
		change(&req)
		denied(t, s, req, errPolicy)
	}
	if preview := send(t, s, previewReq(true)).Preview; preview.Version != 1 || preview.Plan.ProfileName != "" {
		t.Fatalf("manual preview unavailable after profile denial: %+v", preview)
	}
}

func TestProfileDeletionPreservesReviewAndExecution(t *testing.T) {
	dir := t.TempDir()
	s := openService(t, dir, clockTime)
	profile := Profile{Name: "human-read", HumanOnly: true, Checks: true, Minutes: 3, Cap: 3, Credential: "offline"}
	send(t, s, Request{Op: OpCreateProfile, Profile: &profile})
	req := Request{Op: OpPreview, Repo: resource.Repo, PR: resource.PR, ProfileName: profile.Name, Duration: time.Minute, Cap: 2, HumanOnly: true}
	preview := send(t, s, req).Preview
	if p := preview.Plan; p.ProfileName != profile.Name || !plan.IsHumanOnly(p) || p.Cap != req.Cap || p.Duration != req.Duration || len(p.Actions) != 1 ||
		!slices.Contains(preview.Diff, "+ profile "+profile.Name) {
		t.Fatalf("unexpected profiled preview: %+v", preview)
	}
	changed := preview.Plan.Clone()
	changed.ProfileName = ""
	if err := plan.VerifyDigest(changed, preview.Version, plan.VersionRef{}, preview.Digest); err == nil {
		t.Fatal("removing the profile name preserved the digest")
	}
	view := send(t, s, Request{Op: OpDeleteProfile, ProfileName: profile.Name}).Overview
	if len(view.Pending) != 1 || view.Pending[0].Digest != preview.Digest || view.Pending[0].Plan.ProfileName != profile.Name {
		t.Fatalf("deletion changed the pending approval: %+v", view.Pending)
	}
	denied(t, s, req, errPolicy)
	grant := send(t, s, decisionReq(OpApprove, preview)).Receipt
	s = openService(t, dir, clockTime)
	enableHumanReads(t, s)
	result := send(t, s, Request{Op: OpRead, GrantID: grant.RootGrantID})
	if result.Read == nil || result.Read.PR == nil || result.Receipt.Digest != preview.Digest || result.Receipt.Used != 1 {
		t.Fatalf("profiled approval did not execute after deletion and restart: %+v", result)
	}
	next := send(t, s, previewReq(false)).Preview
	if !slices.Contains(next.Diff, "- profile "+profile.Name) {
		t.Fatalf("restart lost the profiled approval baseline: %+v", next.Diff)
	}
}

func TestProfiledWorkerFollowUpsUseCurrentAndApprovedScope(t *testing.T) {
	for _, test := range []struct {
		name    string
		replace *Profile
		args    string
		allow   bool
	}{
		{name: "narrower", args: `{"checks":false,"duration_seconds":60,"cap":1}`, allow: true},
		{name: "deleted", args: `{"checks":false,"duration_seconds":60,"cap":1}`},
		{name: "replacement restricted", replace: &Profile{Minutes: 1, Cap: 1}, args: `{"checks":false,"duration_seconds":90,"cap":2}`},
		{name: "replacement checks", replace: &Profile{Minutes: 3, Cap: 3, Checks: true}, args: `{"checks":true,"duration_seconds":60,"cap":1}`},
		{name: "replacement duration", replace: &Profile{Minutes: 3, Cap: 3}, args: `{"checks":false,"duration_seconds":121,"cap":1}`},
		{name: "replacement cap", replace: &Profile{Minutes: 3, Cap: 3}, args: `{"checks":false,"duration_seconds":60,"cap":3}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := openService(t, t.TempDir(), clockTime)
			profile := Profile{Name: "agent-read", Minutes: 2, Cap: 2, Credential: "offline"}
			send(t, s, Request{Op: OpCreateProfile, Profile: &profile})
			req := Request{Op: OpPreview, Repo: resource.Repo, PR: resource.PR, ProfileName: profile.Name, Duration: 2 * time.Minute, Cap: 2}
			preview := send(t, s, req).Preview
			grant := send(t, s, decisionReq(OpApprove, preview)).Receipt.RootGrantID
			if !test.allow {
				send(t, s, Request{Op: OpDeleteProfile, ProfileName: profile.Name})
			}
			if test.replace != nil {
				replacement := *test.replace
				replacement.Name, replacement.Credential = profile.Name, profile.Credential
				send(t, s, Request{Op: OpCreateProfile, Profile: &replacement})
			}
			want := "denied"
			if test.allow {
				want = "needs_approval"
			}
			enableRunner(t, s, runnerFunc(func(ctx context.Context, role string, handle func(io.Reader, io.Writer) error) error {
				if role != plan.Coordinator {
					t.Errorf("proposal launched unexpected role %q", role)
				}
				calls := []workerCall{{tool: "plans.preview", args: test.args, want: want}}
				return attachWorker(ctx, handle, script(calls, "", nil))
			}))
			send(t, s, Request{Op: OpRun, GrantID: grant})
			waitRuntime(t, s)
			result := send(t, s, Request{Op: OpReceipt, GrantID: grant})
			if test.allow {
				if result.Run.State != "needs_approval" || result.Run.Preview == nil || result.Run.Preview.Plan.ProfileName != profile.Name {
					t.Fatalf("permitted worker proposal lost its profile: %+v", result.Run)
				}
				return
			}
			if result.Run.State != "failed" || result.Run.Reason != "broker_denied" || result.Run.Preview != nil || len(snapshot(t, s).Pending) != 0 {
				t.Fatalf("worker escaped its profile ceilings: %+v", result.Run)
			}
		})
	}
}
