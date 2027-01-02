package broker_test

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/optimm/Purrmit/internal/broker"
	"github.com/optimm/Purrmit/internal/github"
	"github.com/optimm/Purrmit/internal/ledger"
	"github.com/optimm/Purrmit/internal/plan"
)

var errStorageFailure = errors.New("private storage failure")

type failingStore struct {
	ledger.Store
	calls       int
	failAt      int
	after       bool
	failReceipt bool
}

func (s *failingStore) failTransaction(at int, after bool) {
	s.calls, s.failAt, s.after = 0, at, after
}

func (s *failingStore) Transaction(fn func(*ledger.State)) error {
	s.calls++
	if s.calls != s.failAt {
		return s.Store.Transaction(fn)
	}
	if s.after {
		if err := s.Store.Transaction(func(state *ledger.State) {
			// Evaluate the callback on a disposable snapshot before simulating
			// a failed commit.
			candidate := *state
			if state.Root != nil {
				root := *state.Root
				root.Grants = maps.Clone(root.Grants)
				root.Claims = maps.Clone(root.Claims)
				candidate.Root = &root
			}
			candidate.Calls = slices.Clone(state.Calls)
			for i := range candidate.Calls {
				candidate.Calls[i].Attempts = slices.Clone(candidate.Calls[i].Attempts)
			}
			fn(&candidate)
		}); err != nil {
			return err
		}
	}
	return errStorageFailure
}

func (s *failingStore) Receipt(now func() time.Time) (ledger.Receipt, error) {
	receipt, err := s.Store.Receipt(now)
	if s.failReceipt {
		err = errStorageFailure
	}
	return receipt, err
}

func TestStorageFailureStopsCall(t *testing.T) {
	for _, stage := range []struct {
		name       string
		failAt     int
		retryable  bool
		wantUsed   int
		wantCalls  int
		wantResult string
	}{
		{name: "claim", failAt: 1},
		{name: "reserve", failAt: 2, wantCalls: 1},
		{name: "record reply", failAt: 3, wantUsed: 1, wantCalls: 1, wantResult: "reserved"},
		{name: "record retry", failAt: 3, retryable: true, wantUsed: 1, wantCalls: 1, wantResult: "reserved"},
		{name: "release", failAt: 4, wantUsed: 1, wantCalls: 1, wantResult: "response"},
	} {
		for _, after := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/after_callback=%t", stage.name, after), func(t *testing.T) {
				store := &failingStore{Store: ledger.NewMemory()}
				var requests int
				s := newScenarioWithStore(t, store, 4, func(github.Request) (github.Response, error) {
					requests++
					return github.Response{Title: "private release title", Head: head, Retryable: stage.retryable}, nil
				})
				store.failTransaction(stage.failAt, after)
				assertOutcome(t, s.broker.Call(s.pr, s.input(plan.PRRead, "metadata")), broker.Unknown, "ledger_unavailable")

				r := readReceipt(t, s.broker)
				if store.calls != stage.failAt || requests != stage.wantUsed ||
					r.Used != stage.wantUsed || len(r.Calls) != stage.wantCalls || r.Pin != "" {
					t.Fatalf("after failed transaction %d, made %d transactions and %d requests, receipt %+v", stage.failAt, store.calls, requests, r)
				}
				if stage.wantCalls > 0 {
					call := r.Calls[0]
					if call.Decision != broker.InProgress || len(call.Attempts) != stage.wantUsed {
						t.Fatalf("unexpected committed call after failure: %+v", call)
					}
					if stage.wantUsed > 0 && call.Attempts[0].Outcome != stage.wantResult {
						t.Fatalf("unexpected attempt after failure: %+v", call.Attempts[0])
					}
				}
			})
		}
	}
}

func TestStorageFailureDiscardsCachedResultAndReceipt(t *testing.T) {
	store := &failingStore{Store: ledger.NewMemory()}
	var requests int
	s := newScenarioWithStore(t, store, 2, func(github.Request) (github.Response, error) {
		requests++
		return github.Response{Title: "cached title", Head: head}, nil
	})
	const clientKey = "client-key-sensitive-placeholder"
	input := s.input(plan.PRRead, clientKey)
	assertOutcome(t, s.broker.Call(s.pr, input), broker.OK, "allowed")
	if err := store.Transaction(func(state *ledger.State) {
		hashed := fmt.Sprintf("%x", sha256.Sum256([]byte(clientKey)))
		key := ledger.CallKey{ActorID: plan.PRReader, Key: hashed}
		if _, ok := state.Root.Claims[key]; !ok || len(state.Root.Claims) != 1 {
			t.Fatal("expected only the hashed client key in claims")
		}
	}); err != nil {
		t.Fatal(err)
	}

	store.failTransaction(1, true)
	assertOutcome(t, s.broker.Call(s.pr, input), broker.Unknown, "ledger_unavailable")
	if requests != 1 || store.calls != 1 || len(readReceipt(t, s.broker).Calls) != 1 {
		t.Fatal("failed replay made another request or wrote a receipt")
	}
	assertOutcome(t, s.broker.Call(s.pr, input), broker.OK, "allowed")

	store.failReceipt = true
	r, err := s.broker.Receipt()
	if err == nil || err.Error() != "ledger_unavailable" || r.RootGrantID != "" || r.Calls != nil {
		t.Fatalf("failed store released receipt: %+v, %v", r, err)
	}
}

func TestControlStorageFailureWithholdsSessionsAndRevocation(t *testing.T) {
	s := newUnissuedScenario(t, 2)
	store := &failingStore{Store: ledger.NewMemory()}
	adapter := adapterFunc(func(github.Request) (github.Response, error) {
		t.Fatal("unexpected dispatch")
		return github.Response{}, nil
	})
	b := broker.New(store, adapter, s.currentPolicy, s.now)

	store.failTransaction(1, true)
	got, err := b.Issue(s.approval)
	assertSessionError(t, got, err, "ledger_unavailable")
	if r := readReceipt(t, b); r.RootGrantID != "" {
		t.Fatalf("failed issuance persisted a root: %+v", r)
	}
	if _, err := b.Issue(s.approval); err == nil {
		t.Fatal("issuance reused an approval consumed before its commit failed")
	}
	approval := newUnissuedScenario(t, 2).approval
	s.elapsed.Store(int64(time.Second))
	coordinator, err := b.Issue(approval)
	if err != nil {
		t.Fatal(err)
	}
	if r := readReceipt(t, b); !r.ApprovedAt.Equal(s.issuedAt) {
		t.Fatalf("approval timestamp = %s, want event time %s", r.ApprovedAt, s.issuedAt)
	}

	store.failTransaction(1, true)
	got, err = b.Delegate(coordinator, plan.PRReader)
	assertSessionError(t, got, err, "ledger_unavailable")
	if _, err := b.Delegate(coordinator, plan.PRReader); err != nil {
		t.Fatalf("failure left child registration behind: %v", err)
	}

	restarted := broker.New(store, adapter, s.currentPolicy, s.now)
	store.failTransaction(1, true)
	got, err = restarted.Resume("Sam", plan.PRReader)
	assertSessionError(t, got, err, "ledger_unavailable")
	if _, err := restarted.Resume("Sam", plan.PRReader); err != nil {
		t.Fatalf("failure left resumed registration behind: %v", err)
	}

	store.failTransaction(1, true)
	if err := b.Revoke("Sam"); err == nil || err.Error() != "ledger_unavailable" {
		t.Fatalf("failed revocation returned %v", err)
	}
	if r := readReceipt(t, b); r.EndReason != "active" {
		t.Fatalf("failed revocation persisted a change: %+v", r)
	}
	if err := b.Revoke("Sam"); err != nil {
		t.Fatal(err)
	}
}

func TestResumeRequiresTrustedActiveIssuedRole(t *testing.T) {
	store := ledger.NewMemory()
	adapter := adapterFunc(func(github.Request) (github.Response, error) {
		t.Fatal("unexpected dispatch")
		return github.Response{}, nil
	})
	s := newScenarioWithStore(t, store, 2, adapter)
	restarted := broker.New(store, adapter, s.currentPolicy, s.now)
	input := s.input(plan.PRRead, "metadata")

	for _, candidate := range []struct{ human, role, reason string }{
		{"", plan.PRReader, "resume_not_allowed"},
		{plan.PRReader, plan.PRReader, "resume_not_allowed"},
		{"untrusted", plan.Coordinator, "resume_not_allowed"},
		{"Sam", "unissued", "invalid_identity"},
	} {
		got, err := restarted.Resume(candidate.human, candidate.role)
		assertSessionError(t, got, err, candidate.reason)
	}
	got, err := s.broker.Resume("Sam", plan.PRReader)
	assertSessionError(t, got, err, "role_already_bound")
	assertOutcome(t, restarted.Call(s.pr, input), broker.Denied, "invalid_identity")
	assertOutcome(t, restarted.Call(broker.Session{}, input), broker.Denied, "invalid_identity")

	s.elapsed.Store(-int64(time.Second))
	got, err = restarted.Resume("Sam", plan.PRReader)
	assertSessionError(t, got, err, "invalid_identity")
	assertOutcome(t, s.broker.Call(s.pr, input), broker.Denied, "invalid_identity")

	s.elapsed.Store(int64(time.Minute))
	got, err = restarted.Resume("Sam", plan.PRReader)
	assertSessionError(t, got, err, "expired")

	s.elapsed.Store(0)
	original := s.currentPolicy()
	changed := original
	changed.MaxCap--
	s.policy.Store(&changed)
	got, err = restarted.Resume("Sam", plan.PRReader)
	assertSessionError(t, got, err, "policy_changed")
	s.policy.Store(&original)

	if err := store.Transaction(func(state *ledger.State) {
		state.Root.Grants[plan.PRReader] = ledger.Grant{ID: "orphan", ParentID: "missing"}
	}); err != nil {
		t.Fatal(err)
	}
	got, err = restarted.Resume("Sam", plan.PRReader)
	assertSessionError(t, got, err, "invalid_identity")
}

func TestConcurrentResumeBindsRoleOnce(t *testing.T) {
	store := ledger.NewMemory()
	adapter := adapterFunc(func(github.Request) (github.Response, error) {
		return github.Response{Title: "title", Head: head}, nil
	})
	s := newScenarioWithStore(t, store, 2, adapter)
	restarted := broker.New(store, adapter, s.currentPolicy, s.now)
	type binding struct {
		session broker.Session
		err     error
	}
	start, done := make(chan struct{}), make(chan binding, 4)
	for range cap(done) {
		go func() {
			<-start
			session, err := restarted.Resume("Sam", plan.PRReader)
			done <- binding{session, err}
		}()
	}
	close(start)
	successes := 0
	for range cap(done) {
		bound := receive(t, done)
		if bound.err != nil {
			assertSessionError(t, bound.session, bound.err, "role_already_bound")
			continue
		}
		successes++
		assertOutcome(t, restarted.Call(bound.session, s.input(plan.PRRead, "metadata")), broker.OK, "allowed")
	}
	if successes != 1 {
		t.Fatalf("got %d successful bindings, want one", successes)
	}
}

func assertSessionError(t *testing.T, session broker.Session, err error, reason string) {
	t.Helper()
	if session != (broker.Session{}) || err == nil || err.Error() != reason {
		t.Fatalf("got session %+v and error %v, want an empty session and %s", session, err, reason)
	}
}
