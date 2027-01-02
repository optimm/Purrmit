package broker_test

import (
	"context"
	"testing"

	"github.com/optimm/Purrmit/internal/broker"
	"github.com/optimm/Purrmit/internal/github"
	"github.com/optimm/Purrmit/internal/ledger"
	"github.com/optimm/Purrmit/internal/plan"
)

func TestRuntimeBindingsEndOnCloseAndCancellation(t *testing.T) {
	store := ledger.NewMemory()
	adapter := adapterFunc(func(req github.Request) (github.Response, error) {
		if req.Action != plan.PRRead {
			t.Fatalf("unexpected dispatch: %+v", req)
		}
		return github.Response{Title: "offline", Head: head}, nil
	})
	s := newUnissuedScenario(t, 2)
	issuer := broker.New(store, adapter, s.currentPolicy, s.now)
	if _, err := issuer.Issue(s.approval); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b := broker.New(store, adapter, s.currentPolicy, s.now)
	got, err := b.StartRun(ctx, plan.Coordinator)
	assertSessionError(t, got, err, "resume_not_allowed")
	got, err = b.StartHuman(ctx, s.currentPolicy().Human)
	assertSessionError(t, got, err, "resume_not_allowed")
	coordinator, err := b.StartRun(ctx, s.currentPolicy().Human)
	if err != nil {
		t.Fatal(err)
	}
	pr, err := b.Delegate(coordinator, plan.PRReader)
	if err != nil {
		t.Fatal(err)
	}
	checks, err := b.Delegate(coordinator, plan.CheckReader)
	if err != nil {
		t.Fatal(err)
	}
	coordinator.Close()
	got, err = b.Delegate(coordinator, plan.PRReader)
	assertSessionError(t, got, err, "invalid_identity")
	assertOutcome(t, b.Call(pr, s.input(plan.PRRead, "metadata")), broker.OK, "allowed")
	copyOfPR := pr
	pr.Close()
	assertOutcome(t, b.Call(copyOfPR, s.input(plan.PRRead, "new-key")), broker.Denied, "invalid_identity")
	cancel()
	assertOutcome(t, b.Call(checks, s.input(plan.ChecksList, "checks")), broker.Denied, "invalid_identity")

	restarted := broker.New(store, adapter, s.currentPolicy, s.now)
	got, err = restarted.StartRun(context.Background(), s.currentPolicy().Human)
	assertSessionError(t, got, err, "resume_not_allowed")
	if receipt := readReceipt(t, restarted); !receipt.RuntimeUsed || receipt.Used != 1 {
		t.Fatalf("unexpected lifecycle/accounting: %+v", receipt)
	}
}

func newHumanScenario(t *testing.T, store ledger.Store, cap int, adapter adapterFunc) *scenario {
	t.Helper()
	s := newUnissuedScenario(t, cap, []string{"title"}, []string{"status"})
	policy, p := s.currentPolicy(), s.preview.Plan
	p.Roles = []plan.Role{{ID: p.Creator, Perform: []string{plan.PRRead, plan.ChecksList}}}
	policy.HumanPerform, policy.HumanDelegate, policy.Roles = []string{plan.PRRead, plan.ChecksList}, nil, nil
	s.policy.Store(&policy)
	plans := plan.NewStore()
	var err error
	s.preview, err = plans.Preview(p, policy, s.now())
	if err != nil {
		t.Fatal(err)
	}
	s.approval, err = plans.Approve(s.preview.Version, s.preview.Digest, p.Creator, policy, s.now())
	if err != nil {
		t.Fatal(err)
	}
	s.broker = broker.New(store, adapter, s.currentPolicy, s.now)
	issued, err := s.broker.Issue(s.approval)
	if err != nil || issued != (broker.Session{}) {
		t.Fatalf("human approval issued a session or failed: %v", err)
	}
	return s
}

func TestDirectHumanSessionBindsCreatorAndUsesSharedBudget(t *testing.T) {
	var requests []github.Request
	s := newHumanScenario(t, ledger.NewMemory(), 2, func(req github.Request) (github.Response, error) {
		requests = append(requests, req)
		if req.Action == plan.PRRead {
			return github.Response{Title: "offline", Head: head}, nil
		}
		return github.Response{Checks: []github.Check{{Name: "build", Status: "completed"}}}, nil
	})
	b := s.broker
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	for _, impostor := range []string{"Morgan", "sam", plan.Coordinator, plan.PRReader} {
		got, err := b.StartHuman(ctx, impostor)
		assertSessionError(t, got, err, "resume_not_allowed")
	}
	human := s.currentPolicy().Human
	got, err := b.Resume(human, human)
	assertSessionError(t, got, err, "resume_not_allowed")
	got, err = b.StartRun(ctx, human)
	assertSessionError(t, got, err, "resume_not_allowed")
	current := s.currentPolicy()
	narrowed := current
	narrowed.HumanPerform = []string{plan.PRRead}
	narrowed.HumanDelegate = current.HumanPerform
	s.policy.Store(&narrowed)
	got, err = b.StartHuman(ctx, human)
	assertSessionError(t, got, err, "policy_changed")
	if readReceipt(t, b).RuntimeUsed {
		t.Fatal("an unauthorized start consumed the grant")
	}
	s.policy.Store(&current)
	session, err := b.StartHuman(ctx, human)
	if err != nil {
		t.Fatal(err)
	}
	got, err = b.Delegate(session, plan.PRReader)
	assertSessionError(t, got, err, "delegation_not_allowed")
	badResource := s.input(plan.PRRead, "other-PR")
	badResource.Resource.PR++
	assertOutcome(t, b.Call(session, badResource), broker.Denied, "resource_not_allowed")
	assertOutcome(t, b.Call(session, s.input(merge, "merge")), broker.Denied, "action_not_allowed")
	assertOutcome(t, b.Call(session, s.input(plan.ChecksList, "before-pin")), broker.Unknown, "head_not_pinned")
	assertOutcome(t, b.Call(session, s.input(plan.PRRead, "pr")), broker.OK, "allowed")
	assertOutcome(t, b.Call(session, s.input(plan.PRRead, "pr")), broker.OK, "allowed")
	assertOutcome(t, b.Call(session, s.input(plan.ChecksList, "checks")), broker.OK, "allowed")
	assertOutcome(t, b.Call(session, s.input(plan.PRRead, "exhausted")), broker.Denied, "budget_exhausted")
	s.policy.Store(&narrowed)
	assertOutcome(t, b.Call(session, s.input(plan.ChecksList, "checks")), broker.Denied, "policy_changed")
	s.policy.Store(&current)
	if len(requests) != 2 || requests[1].Action != plan.ChecksList || requests[1].Head != head {
		t.Fatalf("unexpected data requests: %+v", requests)
	}
	cancel()
	assertOutcome(t, b.Call(session, s.input(plan.PRRead, "pr")), broker.Denied, "invalid_identity")
	r := readReceipt(t, b)
	if !r.RuntimeUsed || r.Used != r.Cap || r.Pin != head {
		t.Fatalf("unexpected direct grant receipt: %+v", r)
	}
	for _, call := range r.Calls {
		if call.ActorID != human || call.GrantID == "" || call.GrantID == r.RootGrantID || call.GrantID != r.Calls[0].GrantID {
			t.Fatalf("call does not identify the direct human grant: %+v", call)
		}
	}
}

func TestDirectHumanRevocationSuppressesResponse(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	s := newHumanScenario(t, ledger.NewMemory(), 2, func(github.Request) (github.Response, error) {
		close(started)
		<-release
		return github.Response{Title: "offline", Head: head}, nil
	})
	human := s.currentPolicy().Human
	session, err := s.broker.StartHuman(t.Context(), human)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan broker.Result, 1)
	go func() { done <- s.broker.Call(session, s.input(plan.PRRead, "pr")) }()
	receive(t, started)
	err = s.broker.Revoke(human)
	close(release)
	if err != nil {
		t.Fatal(err)
	}
	assertOutcome(t, receive(t, done), broker.Denied, "revoked")
	if r := readReceipt(t, s.broker); r.Pin != "" || r.Used != 1 || len(r.Calls) != 1 || !r.Calls[0].Suppressed {
		t.Fatalf("late response did not reconcile with the receipt: %+v", r)
	}
}
