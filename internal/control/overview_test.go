//go:build cgo && unix

package control

import (
	"context"
	"encoding/json"
	"io"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/optimm/Purrmit/internal/broker"
	"github.com/optimm/Purrmit/internal/plan"
)

func snapshot(t *testing.T, s *Service) *Overview {
	t.Helper()
	resp := send(t, s, Request{Op: OpOverview})
	if resp.Overview == nil || resp.Preview != nil || resp.Receipt != nil || resp.Read != nil || resp.Run != nil {
		t.Fatalf("unexpected overview response: %+v", resp)
	}
	return resp.Overview
}

func TestOverviewPendingReviews(t *testing.T) {
	now := clockTime()
	s := openService(t, t.TempDir(), func() time.Time { return now })
	denied(t, s, Request{Op: OpOverview, Version: 1}, errInvalidRequest)
	initial := snapshot(t, s)
	if initial.Policy.Resource != resource || initial.Policy.Human != human || initial.Pending == nil || initial.Grants == nil || initial.More || initial.RuntimeEnabled {
		t.Fatalf("unexpected initial overview: %+v", initial)
	}
	short := previewReq(false)
	short.Duration = time.Minute
	shortLived := send(t, s, short).Preview
	rejected := send(t, s, previewReq(false)).Preview
	approved := send(t, s, previewReq(true)).Preview
	pending := snapshot(t, s)
	if len(pending.Pending) != 3 || !reflect.DeepEqual(pending.Pending[0], *approved) || !reflect.DeepEqual(pending.Pending[2], *shortLived) {
		t.Fatalf("unexpected pending previews: %+v", pending.Pending)
	}
	pending.Policy.HumanDelegate[0] = "invalid"
	pending.Policy.Roles[0].Delegate[0] = "invalid"
	pending.Policy.Actions[0].Fields[0] = "invalid"
	pending.Pending[0].Plan.Actions[0].Fields[0] = "invalid"
	pending.Pending[0].Diff[0] = "invalid"
	if next := snapshot(t, s); !reflect.DeepEqual(next.Policy, initial.Policy) || !reflect.DeepEqual(next.Pending[0], *approved) {
		t.Fatalf("overview aliased broker data: %+v", next)
	}
	send(t, s, decisionReq(OpReject, rejected))
	now = now.Add(time.Minute)
	other := send(t, s, previewReq(false)).Preview
	if next := snapshot(t, s); len(next.Pending) != 2 || next.Pending[0].Version != other.Version || next.Pending[1].Version != approved.Version {
		t.Fatalf("overview included a rejected or expired proposal: %+v", next.Pending)
	}
	denied(t, s, decisionReq(OpApprove, shortLived), errProposal)
	send(t, s, decisionReq(OpApprove, approved))
	if next := snapshot(t, s); len(next.Pending) != 0 || len(next.Grants) != 1 || next.Grants[0].Receipt.Version != approved.Version {
		t.Fatalf("approval did not update overview: %+v", next)
	}
	denied(t, s, decisionReq(OpApprove, other), errProposal)
	afterApproval := send(t, s, short).Preview
	if next := snapshot(t, s); len(next.Pending) != 1 || !reflect.DeepEqual(next.Pending[0], *afterApproval) {
		t.Fatalf("overview changed the reviewed diff: %+v", next.Pending)
	}
	now = now.Add(time.Minute)
	if next := snapshot(t, s); len(next.Pending) != 0 {
		t.Fatalf("overview included a proposal at its deadline: %+v", next.Pending)
	}
	now = approved.Plan.Deadline
	if next := snapshot(t, s); next.Grants[0].Receipt.EndReason != "expired" {
		t.Fatalf("overview did not reflect the grant deadline: %+v", next.Grants)
	}
}

func TestOverviewInFlightGrantAndRestart(t *testing.T) {
	dir := t.TempDir()
	s := openService(t, dir, clockTime)
	delegated := approveGrant(t, s, false)
	started := make(chan struct{})
	cancel := enableRunner(t, s, runnerFunc(func(ctx context.Context, _ string, _ func(io.Reader, io.Writer) error) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	}))
	send(t, s, Request{Op: OpRun, GrantID: delegated})
	awaitSignal(t, started)
	req := previewReq(false)
	req.HumanOnly = true
	humanPreview := send(t, s, req).Preview
	humanReceipt := send(t, s, decisionReq(OpApprove, humanPreview)).Receipt
	check := func(s *Service, enabled bool, state string) {
		t.Helper()
		view := snapshot(t, s)
		if view.RuntimeEnabled != enabled || len(view.Grants) != 2 || view.More {
			t.Fatalf("unexpected overview: %+v", view)
		}
		direct, worker := view.Grants[0], view.Grants[1]
		if !direct.HumanOnly || direct.Receipt.RootGrantID != humanReceipt.RootGrantID || direct.Run != nil || worker.HumanOnly ||
			worker.Receipt.RootGrantID != delegated || worker.Run == nil || worker.Run.State != state || len(worker.Receipt.Calls) != 0 {
			t.Fatalf("unexpected grant summaries: %+v", view.Grants)
		}
	}
	check(s, true, "running")
	cancel()
	waitRuntime(t, s)
	check(s, true, "failed")
	send(t, s, Request{Op: OpRevoke, GrantID: humanReceipt.RootGrantID})
	send(t, s, previewReq(false))
	restarted := openService(t, dir, clockTime)
	check(restarted, false, "used")
	if next := snapshot(t, restarted); len(next.Pending) != 0 || next.Grants[0].Receipt.EndReason != "revoked" {
		t.Fatalf("unexpected restarted overview: %+v", next)
	}
}

func TestOverviewBoundsRecentEntries(t *testing.T) {
	s := openService(t, t.TempDir(), clockTime)
	for i := 0; i <= overviewLimit; i++ {
		approveGrant(t, s, false)
	}
	for i := 0; i <= overviewLimit; i++ {
		send(t, s, previewReq(false))
	}
	view := snapshot(t, s)
	if !view.More || len(view.Grants) != overviewLimit || len(view.Pending) != overviewLimit {
		t.Fatalf("incorrect overview window sizes: grants=%d pending=%d more=%v", len(view.Grants), len(view.Pending), view.More)
	}
	for i := range overviewLimit {
		if view.Grants[i].Receipt.Version != overviewLimit+1-i || view.Pending[i].Version != 2*(overviewLimit+1)-i {
			t.Fatalf("unexpected version order at position %d", i)
		}
	}
}

func TestOverviewBoundsAuditTailWithoutExposingReadData(t *testing.T) {
	s := openService(t, t.TempDir(), clockTime)
	grant := approveGrant(t, s, false)
	store, _, err := s.openVerifiedGrant(grantVersion(grant))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	b := broker.New(store, &offlineGitHub{resource: resource}, func() plan.Policy { return s.policy }, clockTime)
	coordinator, err := b.StartRun(context.Background(), human)
	if err != nil {
		t.Fatal(err)
	}
	defer coordinator.Close()
	reader, err := b.Delegate(coordinator, plan.PRReader)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	call := broker.Call{Action: plan.PRRead, Resource: resource, Key: "private-test-call-key"}
	for range overviewCallLimit + 1 {
		if result := b.Call(reader, call); result.Decision != broker.OK || result.PR == nil {
			t.Fatalf("offline audit setup failed: %+v", result)
		}
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	view := snapshot(t, s)
	full := send(t, s, Request{Op: OpReceipt, GrantID: grant})
	if len(full.Receipt.Calls) != overviewCallLimit+1 || !view.More || len(view.Grants) != 1 ||
		!reflect.DeepEqual(view.Grants[0].Receipt.Calls, full.Receipt.Calls[1:]) || view.Grants[0].Run.State != "used" {
		t.Fatalf("overview did not retain the recent audit tail: %+v", view)
	}
	wire, err := json.Marshal(view)
	if err != nil || strings.Contains(string(wire), "Offline review") || strings.Contains(string(wire), call.Key) {
		t.Fatalf("overview exposed upstream data or the call key: %s, %v", wire, err)
	}
}
