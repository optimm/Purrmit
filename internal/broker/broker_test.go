package broker_test

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/optimm/Purrmit/internal/broker"
	"github.com/optimm/Purrmit/internal/github"
	"github.com/optimm/Purrmit/internal/ledger"
	"github.com/optimm/Purrmit/internal/plan"
)

const (
	head      = "0123456789abcdef0123456789abcdef01234567"
	movedHead = "fedcba9876543210fedcba9876543210fedcba98"
	merge     = "github.pr.merge"
)

type adapterFunc func(github.Request) (github.Response, error)

func (f adapterFunc) Do(req github.Request) (github.Response, error) { return f(req) }

type scenario struct {
	broker      *broker.Broker
	coordinator broker.Session
	pr          broker.Session
	checks      broker.Session
	resource    plan.Resource
	issuedAt    time.Time
	deadline    time.Time
	elapsed     atomic.Int64
	policy      atomic.Pointer[plan.Policy]
	preview     plan.Preview
	approval    plan.Approval
}

func newScenario(t *testing.T, cap int, adapter adapterFunc, fields ...[]string) *scenario {
	t.Helper()
	return newScenarioWithStore(t, ledger.NewMemory(), cap, adapter, fields...)
}

func newScenarioWithStore(t *testing.T, storage ledger.Store, cap int, adapter adapterFunc, fields ...[]string) *scenario {
	t.Helper()
	s := newUnissuedScenario(t, cap, fields...)
	var err error
	s.broker = broker.New(storage, adapter, s.currentPolicy, s.now)
	s.coordinator, err = s.broker.Issue(s.approval)
	if err != nil {
		t.Fatal(err)
	}
	s.pr, err = s.broker.Delegate(s.coordinator, plan.PRReader)
	if err != nil {
		t.Fatal(err)
	}
	s.checks, err = s.broker.Delegate(s.coordinator, plan.CheckReader)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func newUnissuedScenario(t *testing.T, cap int, fields ...[]string) *scenario {
	t.Helper()
	prFields, checkFields := []string{"title", "draft", "head"}, []string{"name", "status"}
	if len(fields) > 0 {
		prFields, checkFields = fields[0], fields[1]
	}
	s := &scenario{
		resource: plan.Resource{Repo: "acme/widget", PR: 42},
		issuedAt: time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC),
	}
	s.deadline = s.issuedAt.Add(time.Minute)
	roles := []plan.Role{
		{ID: plan.Coordinator, Delegate: []string{plan.PRRead, plan.ChecksList}},
		{ID: plan.PRReader, Parent: plan.Coordinator, Perform: []string{plan.PRRead}},
		{ID: plan.CheckReader, Parent: plan.Coordinator, Perform: []string{plan.ChecksList}},
	}
	actions := []plan.Action{
		{Name: plan.PRRead, Version: "v1", Fields: prFields},
		{Name: plan.ChecksList, Version: "v1", Fields: checkFields},
	}
	policy := plan.Policy{
		Human: "Sam", Resource: s.resource, Roles: roles, Actions: actions,
		HumanDelegate: []string{plan.PRRead, plan.ChecksList}, MaxDuration: time.Minute, MaxCap: cap,
	}
	p := plan.Plan{
		Schema: "v1", Service: "github", Creator: "Sam", Resource: s.resource,
		Roles: roles, Actions: actions, Duration: time.Minute, Deadline: s.deadline, Cap: cap,
	}
	s.policy.Store(&policy)
	store := plan.NewStore()
	var err error
	s.preview, err = store.Preview(p, policy, s.now())
	if err != nil {
		t.Fatal(err)
	}
	s.approval, err = store.Approve(s.preview.Version, s.preview.Digest, "Sam", policy, s.now())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func (s *scenario) now() time.Time             { return s.issuedAt.Add(time.Duration(s.elapsed.Load())) }
func (s *scenario) currentPolicy() plan.Policy { return *s.policy.Load() }

func (s *scenario) input(action, key string) broker.Call {
	return broker.Call{Action: action, Resource: s.resource, Key: key}
}

func assertOutcome(t *testing.T, got broker.Result, decision, reason string) {
	t.Helper()
	if got.Decision != decision || got.Reason != reason {
		t.Fatalf("got %s/%s, want %s/%s", got.Decision, got.Reason, decision, reason)
	}
	if decision != broker.OK && (got.PR != nil || got.Checks != nil) {
		t.Fatalf("%s response released data: %+v", decision, got)
	}
}

func readReceipt(t *testing.T, b *broker.Broker) ledger.Receipt {
	t.Helper()
	receipt, err := b.Receipt()
	if err != nil {
		t.Fatal(err)
	}
	return receipt
}

func receive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case result := <-ch:
		return result
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for concurrent call")
		var zero T
		return zero
	}
}

func TestPinnedPaginationAndRevocation(t *testing.T) {
	var requests []github.Request
	s := newScenario(t, 4, func(req github.Request) (github.Response, error) {
		requests = append(requests, req)
		switch len(requests) {
		case 1:
			return github.Response{Title: "private release title", Head: head}, nil
		case 2:
			return github.Response{Title: "private moved title", Head: movedHead}, nil
		case 3:
			return github.Response{Checks: []github.Check{{Name: "private build", Status: "completed"}}, More: true}, nil
		case 4:
			return github.Response{Checks: []github.Check{{Name: "private test", Status: "pending"}}}, nil
		default:
			t.Fatalf("unexpected upstream request: %+v", req)
			return github.Response{}, nil
		}
	})

	prInput := s.input(plan.PRRead, "metadata")
	first := s.broker.Call(s.pr, prInput)
	assertOutcome(t, first, broker.OK, "allowed")
	if first.PR == nil || first.PR.Head == nil || *first.PR.Head != head || first.PR.Draft == nil || *first.PR.Draft {
		t.Fatalf("metadata projection: %+v", first.PR)
	}
	*first.PR.Title = "caller mutation"
	replay := s.broker.Call(s.pr, prInput)
	if replay.PR == nil || replay.PR.Title == nil || *replay.PR.Title != "private release title" {
		t.Fatalf("cached metadata changed: %+v", replay.PR)
	}
	assertOutcome(t, s.broker.Call(s.pr, s.input(plan.PRRead, "refresh")), broker.Unknown, "head_changed")

	// The same key belongs to a different actor here.
	checkInput := s.input(plan.ChecksList, "metadata")
	checks := s.broker.Call(s.checks, checkInput)
	assertOutcome(t, checks, broker.OK, "allowed")
	if len(checks.Checks) != 2 || *checks.Checks[0].Status != "completed" || *checks.Checks[1].Status != "pending" {
		t.Fatalf("unexpected check results: %+v", checks.Checks)
	}
	*checks.Checks[0].Status = "caller mutation"
	cachedChecks := s.broker.Call(s.checks, checkInput)
	if len(cachedChecks.Checks) != 2 || *cachedChecks.Checks[0].Status != "completed" {
		t.Fatalf("cached checks changed: %+v", cachedChecks)
	}
	assertOutcome(t, s.broker.Call(s.pr, s.input(merge, "merge")), broker.Denied, "action_not_allowed")

	if err := s.broker.Revoke("untrusted"); err == nil {
		t.Fatal("untrusted human revoked root")
	}
	s.elapsed.Store(int64(time.Second))
	if err := s.broker.Revoke("Sam"); err != nil {
		t.Fatal(err)
	}
	assertOutcome(t, s.broker.Call(s.pr, prInput), broker.Denied, "revoked")
	assertOutcome(t, s.broker.Call(s.checks, s.input(plan.ChecksList, "after-revoke")), broker.Denied, "revoked")

	want := []github.Request{
		{Action: plan.PRRead, Resource: s.resource, Page: 1},
		{Action: plan.PRRead, Resource: s.resource, Page: 1},
		{Action: plan.ChecksList, Resource: s.resource, Page: 1, Head: head},
		{Action: plan.ChecksList, Resource: s.resource, Page: 2, Head: head},
	}
	if len(requests) != len(want) {
		t.Fatalf("got %d requests, want %d", len(requests), len(want))
	}
	for i, request := range requests {
		if request != want[i] {
			t.Errorf("request %d: got %+v, want %+v", i, request, want[i])
		}
	}
	r := readReceipt(t, s.broker)
	if r.Pin != head || r.Used != len(requests) || r.EndReason != "revoked" || !r.EndTime.Equal(s.now()) ||
		!r.ExpiresAt.Equal(s.deadline) || r.RootGrantID != "grant-1" {
		t.Fatalf("unexpected receipt: %+v", r)
	}
	for i, count := range []int{1, 0, 1, 2, 0, 0, 0, 0} {
		if got := len(r.Calls[i].Attempts); got != count {
			t.Errorf("call %d recorded %d attempts, want %d", i, got, count)
		}
	}
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{"private release title", "private moved title", "private build", "private test", movedHead} {
		if strings.Contains(string(data), raw) {
			t.Fatalf("receipt contains raw payload %q", raw)
		}
	}
	r.Calls[0].Attempts[0].Outcome = "caller mutation"
	if readReceipt(t, s.broker).Calls[0].Attempts[0].Outcome != "response" {
		t.Fatal("caller changed recorded attempt through receipt")
	}
}

func TestProjectionAndIncompleteChecks(t *testing.T) {
	for _, tc := range []struct {
		name       string
		secondPage github.Response
		decision   string
		reason     string
	}{
		{"complete", github.Response{Checks: []github.Check{{Name: "test", Status: "pending"}}}, broker.OK, "allowed"},
		{"missing status", github.Response{Checks: []github.Check{{Name: "test"}}}, broker.Unknown, "incomplete_checks"},
		{"missing page data", github.Response{}, broker.Unknown, "incomplete_checks"},
		{"wrong head", github.Response{Head: movedHead, Checks: []github.Check{{Name: "test", Status: "completed"}}}, broker.Unknown, "incomplete_checks"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newScenario(t, 3, func(req github.Request) (github.Response, error) {
				if req.Action == plan.PRRead {
					return github.Response{Title: "excluded title", Head: head, Draft: true}, nil
				}
				if req.Head != head {
					t.Fatalf("wanted internally pinned head, got %q", req.Head)
				}
				if req.Page == 1 {
					return github.Response{Checks: []github.Check{{Name: "excluded build", Status: "completed"}}, More: true}, nil
				}
				return tc.secondPage, nil
			}, []string{"draft"}, []string{"status"})
			assertOutcome(t, s.broker.Call(s.checks, s.input(plan.ChecksList, "no-pin")), broker.Unknown, "head_not_pinned")
			pr := s.broker.Call(s.pr, s.input(plan.PRRead, "metadata"))
			assertOutcome(t, pr, broker.OK, "allowed")
			if pr.PR == nil || pr.PR.Title != nil || pr.PR.Head != nil || pr.PR.Draft == nil || !*pr.PR.Draft {
				t.Fatalf("wrong metadata projection: %+v", pr.PR)
			}
			r := s.broker.Call(s.checks, s.input(plan.ChecksList, "checks"))
			assertOutcome(t, r, tc.decision, tc.reason)
			if r.Decision == broker.OK && (len(r.Checks) != 2 || r.Checks[0].Name != nil || r.Checks[0].Status == nil) {
				t.Fatalf("wrong check projection: %+v", r.Checks)
			}
		})
	}
}

func TestInvalidPin(t *testing.T) {
	for _, candidate := range []string{"", head[:39], strings.Repeat("z", 40), head + "0"} {
		t.Run(candidate, func(t *testing.T) {
			s := newScenario(t, 2, func(github.Request) (github.Response, error) {
				return github.Response{Title: "valid title", Head: candidate}, nil
			})
			assertOutcome(t, s.broker.Call(s.pr, s.input(plan.PRRead, "metadata")), broker.Unknown, "invalid_metadata")
			assertOutcome(t, s.broker.Call(s.checks, s.input(plan.ChecksList, "checks")), broker.Unknown, "head_not_pinned")
			if r := readReceipt(t, s.broker); r.Pin != "" || r.Used != 1 {
				t.Fatalf("invalid pin affected ledger: %+v", r)
			}
		})
	}
}

func TestBindingsAndScope(t *testing.T) {
	adapter := func(github.Request) (github.Response, error) {
		t.Fatal("unauthorized request reached adapter")
		return github.Response{}, nil
	}
	s := newScenario(t, 2, adapter)
	other := newScenario(t, 2, adapter)
	if _, err := other.broker.Issue(s.approval); err == nil {
		t.Fatal("created an additional root in one ledger")
	}
	if _, err := broker.New(ledger.NewMemory(), adapterFunc(adapter), s.currentPolicy, s.now).Issue(s.approval); err == nil {
		t.Fatal("reused approval in a different broker")
	}
	if _, err := s.broker.Delegate(s.coordinator, plan.PRReader); err == nil {
		t.Fatal("bound child twice")
	}
	if _, err := s.broker.Delegate(s.coordinator, "merge-reader"); err == nil {
		t.Fatal("bound unapproved child")
	}
	if _, err := s.broker.Delegate(s.pr, plan.CheckReader); err == nil {
		t.Fatal("child delegated sibling")
	}
	assertOutcome(t, s.broker.Call(broker.Session{}, s.input(plan.PRRead, "zero")), broker.Denied, "invalid_identity")
	assertOutcome(t, s.broker.Call(other.pr, s.input(plan.PRRead, "other")), broker.Denied, "invalid_identity")
	assertOutcome(t, s.broker.Call(s.coordinator, s.input(plan.PRRead, "read")), broker.Denied, "action_not_allowed")
	assertOutcome(t, s.broker.Call(s.pr, s.input("github.raw", "unknown")), broker.Denied, "action_not_allowed")
	assertOutcome(t, s.broker.Call(s.checks, s.input(plan.PRRead, "read")), broker.Denied, "action_not_allowed")
	assertOutcome(t, s.broker.Call(s.pr, s.input(plan.PRRead, "")), broker.Denied, "invalid_idempotency_key")
	for _, target := range []plan.Resource{{Repo: "other/widget", PR: 42}, {Repo: s.resource.Repo, PR: 43}} {
		wrong := s.input(plan.PRRead, target.Repo+":"+strconv.Itoa(target.PR))
		wrong.Resource = target
		assertOutcome(t, s.broker.Call(s.pr, wrong), broker.Denied, "resource_not_allowed")
		wrong.Resource = s.resource
		assertOutcome(t, s.broker.Call(s.pr, wrong), broker.Denied, "idempotency_conflict")
	}
	if r := readReceipt(t, s.broker); r.Used != 0 {
		t.Fatalf("denied requests charged budget: %+v", r)
	}
}

func TestRetriesRemainCharged(t *testing.T) {
	for _, tc := range []struct {
		cap      int
		decision string
		reason   string
	}{
		{1, broker.Unknown, "budget_exhausted"},
		{2, broker.OK, "allowed"},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			const rawError = "private retry detail"
			var requests []github.Request
			s := newScenario(t, tc.cap, func(req github.Request) (github.Response, error) {
				requests = append(requests, req)
				if len(requests) == 1 {
					return github.Response{Retryable: true}, errors.New(rawError)
				}
				return github.Response{Title: "title", Head: head}, nil
			})
			input := s.input(plan.PRRead, "retry")
			assertOutcome(t, s.broker.Call(s.pr, input), tc.decision, tc.reason)
			assertOutcome(t, s.broker.Call(s.pr, input), tc.decision, tc.reason)
			assertOutcome(t, s.broker.Call(s.pr, s.input(plan.PRRead, "new")), broker.Denied, "budget_exhausted")
			r := readReceipt(t, s.broker)
			attempts := r.Calls[0].Attempts
			if len(requests) != tc.cap || r.Used != tc.cap || len(attempts) != tc.cap || attempts[0].Outcome != "retryable_error" {
				t.Fatalf("incorrect retry accounting: %+v, requests: %+v", r, requests)
			}
			if len(requests) == 2 && (requests[0] != requests[1] || attempts[1].Outcome != "response") {
				t.Fatalf("incorrect retry target or outcome: %+v %+v", requests, attempts)
			}
			if data, err := json.Marshal(r); err != nil || strings.Contains(string(data), rawError) {
				t.Fatalf("unsafe receipt: %s, %v", data, err)
			}
		})
	}
}

func TestConcurrentDuplicateAndSharedBudget(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	t.Cleanup(unblock)
	var requests atomic.Int32
	s := newScenario(t, 2, func(req github.Request) (github.Response, error) {
		switch requests.Add(1) {
		case 1:
			return github.Response{Title: "metadata", Head: head}, nil
		case 2:
			close(entered)
			<-release
			return github.Response{Checks: []github.Check{{Name: "build", Status: "completed"}}, More: true}, nil
		default:
			return github.Response{}, errors.New("request exceeded budget")
		}
	})
	assertOutcome(t, s.broker.Call(s.pr, s.input(plan.PRRead, "metadata")), broker.OK, "allowed")
	input := s.input(plan.ChecksList, "checks")
	original, duplicate := make(chan broker.Result, 1), make(chan broker.Result, 1)
	go func() { original <- s.broker.Call(s.checks, input) }()
	receive(t, entered)
	go func() { duplicate <- s.broker.Call(s.checks, input) }()
	assertOutcome(t, receive(t, duplicate), broker.InProgress, "call_in_progress")
	different := input
	different.Resource.PR++
	assertOutcome(t, s.broker.Call(s.checks, different), broker.Denied, "idempotency_conflict")
	assertOutcome(t, s.broker.Call(s.pr, s.input(plan.PRRead, "new")), broker.Denied, "budget_exhausted")
	r := readReceipt(t, s.broker)
	checkAttempt := r.Calls[1].Attempts
	if r.Used != 2 || len(checkAttempt) != 1 || checkAttempt[0].Page != 1 ||
		checkAttempt[0].Outcome != "reserved" || !r.Calls[2].Replay || len(r.Calls[2].Attempts) != 0 {
		t.Fatalf("reservation missing during dispatch: %+v", r)
	}
	unblock()
	assertOutcome(t, receive(t, original), broker.Unknown, "budget_exhausted")
	assertOutcome(t, s.broker.Call(s.checks, input), broker.Unknown, "budget_exhausted")
	if requests.Load() != 2 {
		t.Fatalf("dispatched %d requests with shared cap 2", requests.Load())
	}
}

func TestAccessEndsDuringDispatch(t *testing.T) {
	for _, tc := range []struct {
		reason string
		end    func(*testing.T, *scenario)
	}{
		{"revoked", func(t *testing.T, s *scenario) {
			s.elapsed.Store(int64(time.Second))
			if err := s.broker.Revoke("Sam"); err != nil {
				t.Fatal(err)
			}
		}},
		{"expired", func(_ *testing.T, s *scenario) {
			s.elapsed.Store(int64(time.Minute))
		}},
		{"policy_changed", func(_ *testing.T, s *scenario) {
			p := s.currentPolicy()
			p.Resource.PR++
			s.policy.Store(&p)
		}},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			entered, release := make(chan struct{}), make(chan struct{})
			unblock := sync.OnceFunc(func() { close(release) })
			t.Cleanup(unblock)
			var requests atomic.Int32
			s := newScenario(t, 3, func(github.Request) (github.Response, error) {
				if requests.Add(1) != 1 {
					return github.Response{}, errors.New("request dispatched under ended access")
				}
				close(entered)
				<-release
				return github.Response{Title: "suppress this title", Head: head}, nil
			})
			input := s.input(plan.PRRead, "metadata")
			result := make(chan broker.Result, 1)
			go func() { result <- s.broker.Call(s.pr, input) }()
			receive(t, entered)
			tc.end(t, s)
			assertOutcome(t, s.broker.Call(s.pr, input), broker.Denied, tc.reason)
			assertOutcome(t, s.broker.Call(s.checks, s.input(plan.ChecksList, "sibling")), broker.Denied, tc.reason)
			unblock()
			assertOutcome(t, receive(t, result), broker.Denied, tc.reason)
			r := readReceipt(t, s.broker)
			original := r.Calls[0]
			if requests.Load() != 1 || r.Used != 1 || r.Pin != "" || !original.Suppressed ||
				len(original.Attempts) != 1 || len(r.Calls[1].Attempts) != 0 || len(r.Calls[2].Attempts) != 0 {
				t.Fatalf("unexpected ledger after late response: %+v", r)
			}
			if tc.reason != "policy_changed" && (r.EndReason != tc.reason || !r.EndTime.Equal(s.now())) {
				t.Fatalf("end time did not match access ending: %+v", r)
			}
		})
	}
}
