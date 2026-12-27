package broker_test

import (
	"context"
	"testing"

	"agent-security/internal/broker"
	"agent-security/internal/github"
	"agent-security/internal/ledger"
	"agent-security/internal/plan"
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
