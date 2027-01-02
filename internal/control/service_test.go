//go:build cgo && unix

package control

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/optimm/Purrmit/internal/github"
	"github.com/optimm/Purrmit/internal/plan"
)

var resource = plan.Resource{Repo: "acme/widget", PR: 42}

const human = "uid-501"

func clockTime() time.Time {
	return time.Date(2026, time.December, 18, 15, 0, 0, 0, time.FixedZone("test", 5*3600))
}

func openService(t *testing.T, dir string, clock func() time.Time) *Service {
	t.Helper()
	s, err := New(dir, human, resource, clock)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func send(t *testing.T, s *Service, req Request) Response {
	t.Helper()
	resp, err := s.Handle(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func denied(t *testing.T, s *Service, req Request, want error) {
	t.Helper()
	if resp, err := s.Handle(req); resp != (Response{}) || err != want {
		t.Fatalf("%s returned %+v, %v, want empty response and %v", req.Op, resp, err, want)
	}
}

func previewReq(checks bool) Request {
	return Request{Op: OpPreview, Repo: resource.Repo, PR: resource.PR, Duration: maxDuration, Cap: maxCap, Checks: checks}
}

func decisionReq(op string, p *plan.Preview) Request {
	return Request{Op: op, Version: p.Version, Digest: p.Digest}
}

func TestGitHubAppStateBinding(t *testing.T) {
	app := github.AppConfig{AppID: 1, InstallationID: 2, RepositoryID: 3}
	offlineDir := t.TempDir()
	offline := openService(t, offlineDir, clockTime)
	offlineGrant := approveGrant(t, offline, false)
	if _, err := NewWithGitHubApp(offlineDir, human, resource, clockTime, app); err != errHistoryMode {
		t.Fatalf("live mode reopened offline approvals: %v", err)
	}
	if err := os.Remove(filepath.Join(offlineDir, stateFile)); err != nil {
		t.Fatal(err)
	}
	if _, err := NewWithGitHubApp(offlineDir, human, resource, clockTime, app); err != errHistory {
		t.Fatalf("live mode opened an old ledger without its control state: %v", err)
	}
	if _, err := os.Stat(offline.grantPath(grantVersion(offlineGrant))); err != nil {
		t.Fatal(err)
	}

	liveDir := t.TempDir()
	live, err := NewWithGitHubApp(liveDir, human, resource, clockTime, app)
	if err != nil {
		t.Fatal(err)
	}
	preview := send(t, live, previewReq(true))
	if preview.GitHubApp == nil || *preview.GitHubApp != app {
		t.Fatalf("preview mode = %+v, want %+v", preview.GitHubApp, app)
	}
	preview.GitHubApp.AppID++ // Responses do not expose the service's configuration.
	approval := send(t, live, decisionReq(OpApprove, preview.Preview))
	if approval.GitHubApp == nil || *approval.GitHubApp != app {
		t.Fatalf("approval mode = %+v, want %+v", approval.GitHubApp, app)
	}
	overview := send(t, live, Request{Op: OpOverview})
	if overview.Overview == nil || overview.GitHubApp == nil || *overview.GitHubApp != app {
		t.Fatalf("overview mode = %+v, want %+v", overview.GitHubApp, app)
	}
	if _, err := New(liveDir, human, resource, clockTime); err != errHistoryMode {
		t.Fatalf("offline mode reopened live approvals: %v", err)
	}
	for _, other := range []github.AppConfig{
		{AppID: 2, InstallationID: 2, RepositoryID: 3},
		{AppID: 1, InstallationID: 3, RepositoryID: 3},
		{AppID: 1, InstallationID: 2, RepositoryID: 4},
	} {
		if _, err := NewWithGitHubApp(liveDir, human, resource, clockTime, other); err != errHistoryMode {
			t.Fatalf("foreign App configuration %+v reopened live approvals: %v", other, err)
		}
	}
	live, err = NewWithGitHubApp(liveDir, human, resource, clockTime, app)
	if err != nil {
		t.Fatal(err)
	}
	restored := send(t, live, Request{Op: OpReceipt, GrantID: approval.Receipt.RootGrantID})
	if restored.GitHubApp == nil || *restored.GitHubApp != app || restored.Receipt.Digest != preview.Preview.Digest {
		t.Fatalf("restored receipt lost its approval binding: %+v", restored)
	}
}

func TestExactPolicyAndDecision(t *testing.T) {
	dir := t.TempDir()
	s := openService(t, dir, clockTime)
	for _, test := range []struct {
		change func(*Request)
		want   error
	}{
		{func(r *Request) { r.Repo = "acme/other" }, errPolicy},
		{func(r *Request) { r.Repo = "Acme/widget" }, errPolicy},
		{func(r *Request) { r.PR++ }, errPolicy},
		{func(r *Request) { r.Cap++ }, errPolicy},
		{func(r *Request) { r.Duration++ }, errPolicy},
		{func(r *Request) { r.Duration = 0 }, errInvalidRequest},
		{func(r *Request) { r.GrantID = "grant-1" }, errInvalidRequest},
	} {
		req := previewReq(false)
		test.change(&req)
		denied(t, s, req, test.want)
	}
	denied(t, s, Request{Op: OpReceipt, GrantID: "../../grant-1"}, errInvalidRequest)
	denied(t, s, Request{Op: OpReceipt, GrantID: "grant-01"}, errInvalidRequest)
	denied(t, s, Request{Op: OpReceipt, GrantID: "grant-1", Checks: true}, errInvalidRequest)
	denied(t, s, Request{Op: OpReceipt, GrantID: "grant-1"}, errGrant)
	if _, err := os.Lstat(s.grantPath(1)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unknown receipt created a ledger, stat error = %v", err)
	}
	first := send(t, s, previewReq(false)).Preview
	stale := send(t, s, previewReq(true)).Preview
	if first.Version != 1 || first.Plan.Creator != human || first.Plan.Deadline.Location() != time.UTC ||
		!first.Plan.Deadline.Equal(clockTime().Add(maxDuration)) || len(first.Plan.Actions) != 1 ||
		first.Plan.Actions[0].Name != plan.PRRead || len(stale.Plan.Actions) != 2 {
		t.Fatalf("unexpected permission previews: %+v, %+v", first, stale)
	}
	wrong := decisionReq(OpApprove, first)
	wrong.Digest = stale.Digest
	denied(t, s, wrong, errProposal)
	wrong.Digest = first.Digest
	wrong.Repo = resource.Repo
	denied(t, s, wrong, errInvalidRequest)
	receipt := send(t, s, decisionReq(OpApprove, first)).Receipt
	if receipt.RootGrantID != "grant-1" || receipt.Digest != first.Digest || receipt.Approver != human ||
		receipt.Used != 0 || receipt.EndReason != "active" || !receipt.ExpiresAt.Equal(first.Plan.Deadline) {
		t.Fatalf("unexpected approval receipt: %+v", receipt)
	}
	denied(t, s, decisionReq(OpApprove, first), errProposal)
	denied(t, s, decisionReq(OpApprove, stale), errProposal)
	laterPlan := send(t, s, previewReq(true)).Preview
	later := send(t, s, decisionReq(OpApprove, laterPlan)).Receipt
	s = openService(t, dir, clockTime)
	old := send(t, s, Request{Op: OpRevoke, GrantID: receipt.RootGrantID}).Receipt
	current := send(t, s, Request{Op: OpReceipt, GrantID: later.RootGrantID}).Receipt
	if old.EndReason != "revoked" || current.EndReason != "active" {
		t.Fatalf("old-grant revocation affected the wrong root: old = %+v, current = %+v", old, current)
	}
	if _, err := New(dir, "uid-0501", resource, clockTime); err == nil {
		t.Fatal("accepted an invalid transport identity")
	}
	for _, scope := range []struct {
		uid      string
		resource plan.Resource
	}{{"uid-502", resource}, {human, plan.Resource{Repo: resource.Repo, PR: resource.PR + 1}}} {
		if _, err := New(dir, scope.uid, scope.resource, clockTime); err != errHistory {
			t.Fatalf("reopened under a foreign scope: %v", err)
		}
	}
}

func TestConcurrentApprovalAndRejection(t *testing.T) {
	s := openService(t, t.TempDir(), clockTime)
	first := send(t, s, previewReq(false)).Preview
	second := send(t, s, previewReq(true)).Preview
	var wg sync.WaitGroup
	results := make(chan error, 4)
	for _, candidate := range []*plan.Preview{first, second, first, second} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := s.Handle(decisionReq(OpApprove, candidate))
			results <- err
		}()
	}
	wg.Wait()
	close(results)
	successes := 0
	for err := range results {
		if err == nil {
			successes++
		} else if err != errProposal {
			t.Fatal(err)
		}
	}
	if successes != 1 {
		t.Fatalf("approved %d concurrent candidates, want one", successes)
	}
	rejected := send(t, s, previewReq(false)).Preview
	if result := send(t, s, decisionReq(OpReject, rejected)); result.Rejected != rejected.Version {
		t.Fatalf("unexpected decision: %+v", result)
	}
	denied(t, s, decisionReq(OpApprove, rejected), errProposal)
	denied(t, s, decisionReq(OpReject, rejected), errProposal)
}

func TestExpiryAndRestartKeepHighWaterAndBaseline(t *testing.T) {
	dir := t.TempDir()
	now := clockTime()
	clock := func() time.Time { return now }
	s := openService(t, dir, clock)
	firstPreview := send(t, s, previewReq(false)).Preview
	first := send(t, s, decisionReq(OpApprove, firstPreview)).Receipt
	expired := send(t, s, previewReq(true)).Preview
	now = expired.Plan.Deadline
	denied(t, s, decisionReq(OpApprove, expired), errProposal)
	denied(t, s, decisionReq(OpReject, expired), errProposal)
	beforeRestart := send(t, s, previewReq(true)).Preview
	s = openService(t, dir, clock)
	afterRestart := send(t, s, previewReq(true)).Preview
	if afterRestart.Version != beforeRestart.Version+1 || afterRestart.Digest == beforeRestart.Digest ||
		!slices.Contains(afterRestart.Diff, "+ role check-reader") {
		t.Fatalf("restart changed baseline or reused preview: before = %+v, after = %+v", beforeRestart, afterRestart)
	}
	denied(t, s, decisionReq(OpApprove, beforeRestart), errProposal)
	second := send(t, s, decisionReq(OpApprove, afterRestart)).Receipt
	if second.Baseline != (plan.VersionRef{Version: first.Version, Digest: first.Digest}) {
		t.Fatalf("second grant receipt lost the reviewed baseline: %+v", second)
	}
	now = now.Add(time.Minute)
	revoked := send(t, s, Request{Op: OpRevoke, GrantID: second.RootGrantID}).Receipt
	if revoked.EndReason != "revoked" || !revoked.EndTime.Equal(now) {
		t.Fatalf("unexpected revocation: %+v", revoked)
	}
	now = now.Add(time.Minute)
	s = openService(t, dir, clock)
	old := send(t, s, Request{Op: OpReceipt, GrantID: first.RootGrantID}).Receipt
	if old.EndReason != "expired" || old.Digest != first.Digest {
		t.Fatalf("unexpected old receipt: %+v", old)
	}
	repeated := send(t, s, Request{Op: OpRevoke, GrantID: second.RootGrantID}).Receipt
	if repeated.EndReason != "revoked" || !repeated.EndTime.Equal(revoked.EndTime) {
		t.Fatalf("repeated revocation changed effective end: %+v", repeated)
	}
	latest := send(t, s, previewReq(true)).Preview
	if len(latest.Diff) != 0 {
		t.Fatalf("expected identical plan against the newly promoted baseline: %v", latest.Diff)
	}
}

func TestIssuanceFailureAndInterruptedPublication(t *testing.T) {
	t.Run("failed before publication", func(t *testing.T) {
		dir := t.TempDir()
		clockReads := 0
		s := openService(t, dir, func() time.Time {
			clockReads++
			if clockReads >= 3 {
				return clockTime().Add(maxDuration)
			}
			return clockTime()
		})
		p := send(t, s, previewReq(true)).Preview
		denied(t, s, decisionReq(OpApprove, p), errHistory)
		denied(t, s, previewReq(true), errHistory)
		denied(t, s, Request{Op: OpReceipt, GrantID: "grant-1"}, errGrant)
		s = openService(t, dir, clockTime)
		denied(t, s, decisionReq(OpApprove, p), errProposal)
		fresh := send(t, s, previewReq(true)).Preview
		if fresh.Version != p.Version+1 || !slices.Equal(fresh.Diff, p.Diff) {
			t.Fatalf("failed issuance changed the next preview: %+v", fresh)
		}
		if receipt := send(t, s, decisionReq(OpApprove, fresh)).Receipt; receipt.Baseline != (plan.VersionRef{}) {
			t.Fatalf("failed approval became the baseline: %+v", receipt)
		}
	})
	t.Run("completed publication before committing manifest", func(t *testing.T) {
		dir := t.TempDir()
		s := openService(t, dir, clockTime)
		p := send(t, s, previewReq(true)).Preview
		approval, err := s.plans.Approve(p.Version, p.Digest, human, s.policy, clockTime())
		if err != nil {
			t.Fatal(err)
		}
		pending := s.state
		pending.Issuing = plan.VersionRef{Version: p.Version, Digest: p.Digest}
		if err := s.save(pending); err != nil {
			t.Fatal(err)
		}
		receipt, err := s.issue(p.Version, approval)
		if err != nil {
			t.Fatal(err)
		}
		s = openService(t, dir, clockTime)
		restored := send(t, s, Request{Op: OpReceipt, GrantID: receipt.RootGrantID}).Receipt
		if restored.Digest != p.Digest || len(send(t, s, previewReq(true)).Preview.Diff) != 0 {
			t.Fatalf("completed ledger publication was not recovered: %+v", restored)
		}
	})
}

func TestRejectsDamagedHistory(t *testing.T) {
	for _, problem := range []string{"missing old ledger", "missing latest ledger", "corrupt ledger", "foreign ledger", "missing metadata", "hardlinked metadata"} {
		t.Run(problem, func(t *testing.T) {
			dir := t.TempDir()
			s := openService(t, dir, clockTime)
			for _, checks := range []bool{false, true} {
				p := send(t, s, previewReq(checks)).Preview
				send(t, s, decisionReq(OpApprove, p))
			}
			var err error
			switch problem {
			case "missing old ledger":
				err = os.Remove(s.grantPath(1))
			case "missing latest ledger":
				err = os.Remove(s.grantPath(2))
			case "corrupt ledger":
				err = os.WriteFile(s.grantPath(1), []byte("invalid sqlite"), 0600)
			case "foreign ledger":
				foreign := openService(t, t.TempDir(), clockTime)
				p := send(t, foreign, previewReq(true)).Preview
				send(t, foreign, decisionReq(OpApprove, p))
				var contents []byte
				contents, err = os.ReadFile(foreign.grantPath(1))
				if err != nil {
					t.Fatal(err)
				}
				err = os.WriteFile(s.grantPath(1), contents, 0600)
			case "missing metadata":
				err = os.Remove(filepath.Join(dir, stateFile))
			case "hardlinked metadata":
				err = os.Link(filepath.Join(dir, stateFile), filepath.Join(t.TempDir(), "linked"))
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err := New(dir, human, resource, clockTime); err != errHistory || strings.Contains(err.Error(), dir) {
				t.Fatalf("opened damaged history or returned an unexpected error: %v", err)
			}
		})
	}
}
