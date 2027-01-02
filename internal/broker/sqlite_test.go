//go:build cgo && unix

package broker_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/optimm/Purrmit/internal/broker"
	"github.com/optimm/Purrmit/internal/github"
	"github.com/optimm/Purrmit/internal/ledger"
	"github.com/optimm/Purrmit/internal/ledger/sqlite"
	"github.com/optimm/Purrmit/internal/plan"
)

const (
	sqliteCrashPathEnv  = "AGENT_SECURITY_TEST_CRASH_SQLITE_DB"
	sqliteCrashStageEnv = "AGENT_SECURITY_TEST_CRASH_SQLITE_STAGE"
	sqliteCrashExit     = 73
	sqliteKeyPrefix     = "raw-idempotency-key-sqlite-"
	sqlitePrivateTitle  = "private SQLite metadata title"
	sqlitePrivateCheck  = "private SQLite check name"
	sqliteFakeSecret    = "github-installation-token-sqlite-test-sentinel"
	sqliteDeniedRepo    = "private-sqlite-denied-repository/widget"
)

func openSQLite(t *testing.T, path string) (*sqlite.Store, func()) {
	t.Helper()
	store, err := sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	closeStore := sync.OnceFunc(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	t.Cleanup(closeStore)
	return store, closeStore
}

func resumeSQLite(t *testing.T, b *broker.Broker, role string) broker.Session {
	t.Helper()
	session, err := b.Resume("Sam", role)
	if err != nil {
		t.Fatal(err)
	}
	return session
}

func TestSQLiteDirectHumanGrantSurvivesReopenAndCannotReplay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "human.db")
	store, closeStore := openSQLite(t, path)
	var requests int
	adapter := adapterFunc(func(github.Request) (github.Response, error) {
		requests++
		return github.Response{Title: sqlitePrivateTitle, Head: head}, nil
	})
	s := newHumanScenario(t, store, 2, adapter)
	human := s.currentPolicy().Human
	if err := store.Transaction(func(state *ledger.State) {
		root := state.Root
		if grant := root.Grants[human]; len(root.Grants) != 1 || grant.ID == "" || grant.ParentID != root.ID {
			t.Fatalf("invalid direct grant: %+v", root.Grants)
		}
		root.Grants[plan.Coordinator] = ledger.Grant{ID: "unexpected-grant", ParentID: root.ID}
	}); err == nil {
		t.Fatal("SQLite accepted an agent binding on a human-only root")
	}
	closeStore()

	active, closeActive := openSQLite(t, path)
	b := broker.New(active, adapter, s.currentPolicy, s.now)
	session, err := b.StartHuman(t.Context(), human)
	if err != nil {
		t.Fatal(err)
	}
	assertOutcome(t, b.Call(session, s.input(plan.PRRead, sqliteKeyPrefix+"human")), broker.OK, "allowed")
	session.Close()
	want := readReceipt(t, b)
	closeActive()

	reopened, _ := openSQLite(t, path)
	b = broker.New(reopened, adapter, s.currentPolicy, s.now)
	got, err := b.StartHuman(t.Context(), human)
	assertSessionError(t, got, err, "resume_not_allowed")
	got, err = b.Resume(human, human)
	assertSessionError(t, got, err, "resume_not_allowed")
	if r := readReceipt(t, b); !reflect.DeepEqual(r, want) || !r.RuntimeUsed || r.Used != 1 || requests != 1 {
		t.Fatalf("unexpected direct human grant after reopen: %+v", r)
	}
	assertSQLiteReceiptRedacted(t, want)
	assertSQLiteFilesRedacted(t, path)
}

func TestSQLiteRecoversAfterProcessExit(t *testing.T) {
	const cap = 5
	if path := os.Getenv(sqliteCrashPathEnv); path != "" {
		store, err := sqlite.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()
		requests := 0
		s := newScenarioWithStore(t, store, cap, func(req github.Request) (github.Response, error) {
			requests++
			switch requests {
			case 1:
				if req.Action == plan.PRRead && req.Page == 1 {
					return github.Response{Title: sqlitePrivateTitle, Head: head}, nil
				}
			case 2:
				if req.Action == plan.ChecksList && req.Head == head && req.Page == 1 {
					return github.Response{Retryable: true}, errors.New(sqliteFakeSecret)
				}
			case 3:
				if req.Action == plan.ChecksList && req.Head == head && req.Page == 1 {
					return github.Response{Checks: []github.Check{{Name: sqlitePrivateCheck, Status: "completed"}}, More: true}, nil
				}
			case 4:
				if req.Action == plan.ChecksList && req.Head == head && req.Page == 2 {
					// The reservation committed, and the adapter has not returned an outcome.
					os.Exit(sqliteCrashExit)
				}
			}
			t.Fatalf("unexpected request %d: %+v", requests, req)
			return github.Response{}, nil
		})
		metadata := s.broker.Call(s.pr, s.input(plan.PRRead, sqliteKeyPrefix+"metadata"))
		assertOutcome(t, metadata, broker.OK, "allowed")
		if metadata.PR == nil || metadata.PR.Title == nil || *metadata.PR.Title != sqlitePrivateTitle {
			t.Fatal("projected response unavailable before exit")
		}
		denied := s.input(plan.PRRead, sqliteKeyPrefix+"denied")
		denied.Resource.Repo = sqliteDeniedRepo
		assertOutcome(t, s.broker.Call(s.pr, denied), broker.Denied, "resource_not_allowed")
		s.broker.Call(s.checks, s.input(plan.ChecksList, sqliteKeyPrefix+"interrupted"))
		t.Fatal("expected the process to exit at the second page dispatch")
	}

	path := filepath.Join(t.TempDir(), "broker.db")
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, executable, "-test.run=^TestSQLiteRecoversAfterProcessExit$")
	cmd.Env = append(os.Environ(), sqliteCrashPathEnv+"="+path)
	output, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != sqliteCrashExit {
		t.Fatalf("expected exit at adapter entry, got %v (%v)\n%s", err, ctx.Err(), output)
	}
	assertSQLiteRedacted(t, "subprocess output", output)
	assertSQLiteFilesRedacted(t, path)

	store, _ := openSQLite(t, path)
	s := newUnissuedScenario(t, cap)
	var requests []github.Request
	b := broker.New(store, adapterFunc(func(req github.Request) (github.Response, error) {
		requests = append(requests, req)
		return github.Response{Checks: []github.Check{{Name: sqlitePrivateCheck, Status: "completed"}}}, nil
	}), s.currentPolicy, s.now)
	r := readReceipt(t, b)
	if r.Version != s.preview.Version || r.Digest != s.preview.Digest || r.Approver != s.currentPolicy().Human ||
		!r.ApprovedAt.Equal(s.approval.ApprovedAt()) ||
		r.RootGrantID == "" || r.Resource != s.resource || r.Pin != head || r.Used != 4 || r.Cap != cap ||
		!r.ExpiresAt.Equal(s.deadline) || r.EndReason != "active" || len(r.Calls) != 3 {
		t.Fatalf("unexpected recovered root or call history: %+v", r)
	}
	metadata, denied, interrupted := r.Calls[0], r.Calls[1], r.Calls[2]
	if metadata.Decision != broker.OK || metadata.Reason != "allowed" || metadata.ActorID != plan.PRReader ||
		metadata.GrantID == "" || len(metadata.Attempts) != 1 || metadata.Attempts[0].Outcome != "response" ||
		denied.Decision != broker.Denied || denied.Reason != "resource_not_allowed" || len(denied.Attempts) != 0 {
		t.Fatalf("unexpected recovered completed calls: %+v, %+v", metadata, denied)
	}
	if interrupted.Decision != broker.Unknown || interrupted.Reason != "dispatch_uncertain" ||
		interrupted.ActorID != plan.CheckReader || interrupted.GrantID == "" || interrupted.GrantID == metadata.GrantID ||
		!sqliteAttemptsMatch(interrupted.Attempts, []int{1, 1, 2}, []string{"retryable_error", "response", "unknown"}) ||
		interrupted.Attempts[2].Reason != "dispatch_uncertain" {
		t.Fatalf("unexpected recovered interrupted call: %+v", interrupted)
	}

	if _, err := b.Resume("another-human", plan.PRReader); err == nil {
		t.Fatal("unauthorized human resumed existing grant")
	}
	if _, err := b.Resume(s.currentPolicy().Human, "unissued-role"); err == nil {
		t.Fatal("resumed an unissued role")
	}
	pr := resumeSQLite(t, b, plan.PRReader)
	checks := resumeSQLite(t, b, plan.CheckReader)
	assertOutcome(t, b.Call(pr, s.input(plan.PRRead, sqliteKeyPrefix+"metadata")), broker.Unknown, "result_unavailable")
	assertOutcome(t, b.Call(checks, s.input(plan.ChecksList, sqliteKeyPrefix+"interrupted")), broker.Unknown, "dispatch_uncertain")
	deniedInput := s.input(plan.PRRead, sqliteKeyPrefix+"denied")
	deniedInput.Resource.Repo = sqliteDeniedRepo
	assertOutcome(t, b.Call(pr, deniedInput), broker.Denied, "resource_not_allowed")
	assertOutcome(t, b.Call(pr, s.input(plan.PRRead, deniedInput.Key)), broker.Denied, "idempotency_conflict")
	if len(requests) != 0 {
		t.Fatalf("replayed or conflicting keys dispatched %d requests", len(requests))
	}
	assertOutcome(t, b.Call(checks, s.input(plan.ChecksList, sqliteKeyPrefix+"fresh")), broker.OK, "allowed")
	assertOutcome(t, b.Call(pr, s.input(plan.PRRead, sqliteKeyPrefix+"exhausted")), broker.Denied, "budget_exhausted")
	wantRequest := github.Request{Action: plan.ChecksList, Resource: s.resource, Head: head, Page: 1}
	if len(requests) != 1 || requests[0] != wantRequest {
		t.Fatalf("fresh dispatch did not use recovered pin and remaining budget: %+v", requests)
	}
	r = readReceipt(t, b)
	if r.Used != cap || len(r.Calls) != 9 || sqliteAttemptCount(r) != cap {
		t.Fatalf("recovered usage does not reconcile with recorded attempts: %+v", r)
	}
	for index, grantID := range []string{metadata.GrantID, interrupted.GrantID, denied.GrantID} {
		call := r.Calls[index+3]
		if !call.Replay || call.GrantID != grantID || len(call.Attempts) != 0 {
			t.Errorf("unexpected replay audit row: %+v", call)
		}
	}
	assertSQLiteReceiptRedacted(t, r)
	assertSQLiteFilesRedacted(t, path)
}

func TestSQLiteSharedCapAndRevocationDuringDispatch(t *testing.T) {
	const cap = 5
	path := filepath.Join(t.TempDir(), "broker.db")
	store, closeStore := openSQLite(t, path)
	pageStarted, refreshStarted, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	var requests, reads, firstPageCalls atomic.Int32
	s := newScenarioWithStore(t, store, cap, func(req github.Request) (github.Response, error) {
		requests.Add(1)
		switch {
		case req.Action == plan.PRRead:
			switch reads.Add(1) {
			case 1:
				return github.Response{Title: sqlitePrivateTitle, Head: head}, nil
			case 2:
				close(refreshStarted)
				<-release
				return github.Response{Title: sqlitePrivateTitle, Head: head}, nil
			}
		case req.Action == plan.ChecksList && req.Head == head && req.Page == 1:
			if firstPageCalls.Add(1) == 1 {
				return github.Response{Retryable: true}, errors.New(sqliteFakeSecret)
			}
			return github.Response{Checks: []github.Check{{Name: sqlitePrivateCheck, Status: "completed"}}, More: true}, nil
		case req.Action == plan.ChecksList && req.Head == head && req.Page == 2:
			close(pageStarted)
			<-release
			return github.Response{Checks: []github.Check{{Name: sqlitePrivateCheck, Status: "completed"}}}, nil
		}
		return github.Response{}, errors.New("unexpected SQLite adapter request")
	})
	assertOutcome(t, s.broker.Call(s.pr, s.input(plan.PRRead, sqliteKeyPrefix+"pin")), broker.OK, "allowed")
	checksInput := s.input(plan.ChecksList, sqliteKeyPrefix+"pages")
	checkResult, readResults := make(chan broker.Result, 1), make(chan broker.Result, 2)
	go func() { checkResult <- s.broker.Call(s.checks, checksInput) }()
	receive(t, pageStarted)
	for _, key := range []string{"refresh-one", "refresh-two"} {
		go func() { readResults <- s.broker.Call(s.pr, s.input(plan.PRRead, sqliteKeyPrefix+key)) }()
	}
	receive(t, refreshStarted)
	assertOutcome(t, receive(t, readResults), broker.Denied, "budget_exhausted")
	assertOutcome(t, s.broker.Call(s.checks, checksInput), broker.InProgress, "call_in_progress")
	inFlight := readReceipt(t, s.broker)
	if inFlight.Used != cap || int(requests.Load()) != cap || sqliteAttemptCount(inFlight) != cap || len(inFlight.Calls) != 5 ||
		!sqliteAttemptsMatch(inFlight.Calls[1].Attempts, []int{1, 1, 2}, []string{"retryable_error", "response", "reserved"}) ||
		!inFlight.Calls[4].Replay || len(inFlight.Calls[4].Attempts) != 0 {
		t.Fatalf("in-flight requests do not reconcile with shared cap: %+v", inFlight)
	}

	s.elapsed.Store(int64(time.Second))
	if err := s.broker.Revoke("Sam"); err != nil {
		t.Fatal(err)
	}
	assertOutcome(t, s.broker.Call(s.checks, checksInput), broker.Denied, "revoked")
	unblock()
	assertOutcome(t, receive(t, checkResult), broker.Denied, "revoked")
	assertOutcome(t, receive(t, readResults), broker.Denied, "revoked")
	r := readReceipt(t, s.broker)
	if r.EndReason != "revoked" || !r.EndTime.Equal(s.now()) || r.Used != cap || sqliteAttemptCount(r) != cap ||
		int(requests.Load()) != cap || len(r.Calls) != 6 {
		t.Fatalf("unexpected receipt after revocation: %+v", r)
	}
	var suppressed int
	for _, call := range r.Calls {
		if call.Suppressed && call.Decision == broker.Denied && call.Reason == "revoked" && len(call.Attempts) != 0 {
			suppressed++
		}
	}
	if suppressed != 2 {
		t.Fatalf("expected both in-flight results to be suppressed: %+v", r)
	}
	assertSQLiteReceiptRedacted(t, r)
	assertSQLiteFilesRedacted(t, path)
	closeStore()

	reopened, _ := openSQLite(t, path)
	b := broker.New(reopened, adapterFunc(func(github.Request) (github.Response, error) {
		t.Fatal("revoked grant dispatched after reopening")
		return github.Response{}, nil
	}), s.currentPolicy, s.now)
	if recovered := readReceipt(t, b); !reflect.DeepEqual(recovered, r) {
		t.Fatalf("reopened receipt changed after revocation\n got: %+v\nwant: %+v", recovered, r)
	}
	if _, err := b.Resume("Sam", plan.CheckReader); err == nil || err.Error() != "revoked" {
		t.Fatalf("resuming a revoked grant: %v", err)
	}
}

type crashBoundaryStore struct {
	ledger.Store
	afterCallback func(*ledger.State)
	afterCommit   func()
}

func (s *crashBoundaryStore) Transaction(fn func(*ledger.State)) error {
	err := s.Store.Transaction(func(state *ledger.State) {
		fn(state)
		if s.afterCallback != nil {
			s.afterCallback(state)
		}
	})
	if err == nil && s.afterCommit != nil {
		s.afterCommit()
	}
	return err
}

func TestSQLiteRecoversAtCommitBoundaries(t *testing.T) {
	const key = sqliteKeyPrefix + "commit-boundary"
	if stage := os.Getenv(sqliteCrashStageEnv); stage != "" {
		store, err := sqlite.Create(os.Getenv(sqliteCrashPathEnv))
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()
		boundary := &crashBoundaryStore{Store: store}
		requests := 0
		s := newScenarioWithStore(t, boundary, 2, func(req github.Request) (github.Response, error) {
			if req.Action != plan.PRRead || req.Page != 1 || requests != 0 {
				t.Fatalf("unexpected dispatch: %+v", req)
			}
			requests++
			return github.Response{Title: sqlitePrivateTitle, Head: head}, nil
		})
		var pendingAttempt string
		boundary.afterCallback = func(state *ledger.State) {
			attempts := state.Calls[0].Attempts
			if len(attempts) == 0 {
				return
			}
			pendingAttempt = attempts[0].Outcome
			if stage == "uncommitted reservation" && pendingAttempt == "reserved" && requests == 0 {
				os.Exit(sqliteCrashExit)
			}
		}
		boundary.afterCommit = func() {
			if (stage == "committed reservation" && pendingAttempt == "reserved" && requests == 0) ||
				(stage == "recorded response" && pendingAttempt == "response" && requests == 1) {
				os.Exit(sqliteCrashExit)
			}
		}
		s.broker.Call(s.pr, s.input(plan.PRRead, key))
		t.Fatalf("expected exit at %s", stage)
	}

	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		stage   string
		attempt string
	}{
		{stage: "uncommitted reservation"},
		{stage: "committed reservation", attempt: "unknown"},
		{stage: "recorded response", attempt: "response"},
	} {
		t.Run(tc.stage, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "broker.db")
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, executable, "-test.run=^TestSQLiteRecoversAtCommitBoundaries$")
			cmd.Env = append(os.Environ(), sqliteCrashPathEnv+"="+path, sqliteCrashStageEnv+"="+tc.stage)
			output, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != sqliteCrashExit {
				t.Fatalf("expected exit at %s, got %v (%v)\n%s", tc.stage, err, ctx.Err(), output)
			}
			assertSQLiteRedacted(t, "subprocess output", output)
			assertSQLiteFilesRedacted(t, path)

			store, _ := openSQLite(t, path)
			s := newUnissuedScenario(t, 2)
			requests := 0
			b := broker.New(store, adapterFunc(func(github.Request) (github.Response, error) {
				requests++
				return github.Response{Title: sqlitePrivateTitle, Head: head}, nil
			}), s.currentPolicy, s.now)
			r := readReceipt(t, b)
			pages, outcomes := []int{}, []string{}
			if tc.attempt != "" {
				pages, outcomes = []int{1}, []string{tc.attempt}
			}
			if r.Pin != "" || r.Used != len(pages) || len(r.Calls) != 1 ||
				r.Calls[0].Decision != broker.Unknown || r.Calls[0].Reason != "dispatch_uncertain" ||
				!sqliteAttemptsMatch(r.Calls[0].Attempts, pages, outcomes) {
				t.Fatalf("unexpected receipt after recovery at %s: %+v", tc.stage, r)
			}
			pr := resumeSQLite(t, b, plan.PRReader)
			assertOutcome(t, b.Call(pr, s.input(plan.PRRead, key)), broker.Unknown, "dispatch_uncertain")
			if requests != 0 {
				t.Fatal("replay dispatched an interrupted call")
			}
			assertOutcome(t, b.Call(pr, s.input(plan.PRRead, sqliteKeyPrefix+"fresh")), broker.OK, "allowed")
			r = readReceipt(t, b)
			if requests != 1 || r.Pin != head || r.Used != len(pages)+1 || sqliteAttemptCount(r) != r.Used ||
				len(r.Calls) != 3 || !r.Calls[1].Replay {
				t.Fatalf("recovered reservations and fresh dispatch do not reconcile: %+v", r)
			}
			assertSQLiteReceiptRedacted(t, r)
			assertSQLiteFilesRedacted(t, path)
		})
	}
}

func TestSQLiteRevocationStopsContinuationWithSpareBudget(t *testing.T) {
	for _, tc := range []struct {
		name        string
		response    github.Response
		err         error
		wantAttempt string
	}{
		{"next page", github.Response{
			Checks: []github.Check{{Name: sqlitePrivateCheck, Status: "completed"}}, More: true,
		}, nil, "response"},
		{"retry", github.Response{Retryable: true}, errors.New(sqliteFakeSecret), "retryable_error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const cap = 4
			path := filepath.Join(t.TempDir(), "broker.db")
			store, _ := openSQLite(t, path)
			entered, release := make(chan struct{}), make(chan struct{})
			unblock := sync.OnceFunc(func() { close(release) })
			defer unblock()
			var requests atomic.Int32
			s := newScenarioWithStore(t, store, cap, func(req github.Request) (github.Response, error) {
				switch requests.Add(1) {
				case 1:
					return github.Response{Title: sqlitePrivateTitle, Head: head}, nil
				case 2:
					if req.Action == plan.ChecksList && req.Head == head && req.Page == 1 {
						close(entered)
						<-release
						return tc.response, tc.err
					}
				}
				return github.Response{}, errors.New("unexpected continuation")
			})
			assertOutcome(t, s.broker.Call(s.pr, s.input(plan.PRRead, sqliteKeyPrefix+"metadata")), broker.OK, "allowed")
			done := make(chan broker.Result, 1)
			go func() { done <- s.broker.Call(s.checks, s.input(plan.ChecksList, sqliteKeyPrefix+"checks")) }()
			receive(t, entered)
			if err := s.broker.Revoke("Sam"); err != nil {
				t.Fatal(err)
			}
			unblock()
			assertOutcome(t, receive(t, done), broker.Denied, "revoked")
			r := readReceipt(t, s.broker)
			if r.EndReason != "revoked" || r.Used != 2 || r.Cap != cap || int(requests.Load()) != r.Used ||
				sqliteAttemptCount(r) != r.Used || len(r.Calls) != 2 || !r.Calls[1].Suppressed ||
				!sqliteAttemptsMatch(r.Calls[1].Attempts, []int{1}, []string{tc.wantAttempt}) {
				t.Fatalf("revoked continuation did not reconcile with dispatch: %+v", r)
			}
			assertSQLiteReceiptRedacted(t, r)
			assertSQLiteFilesRedacted(t, path)
		})
	}
}

func sqliteAttemptsMatch(attempts []ledger.Attempt, pages []int, outcomes []string) bool {
	if len(attempts) != len(pages) || len(attempts) != len(outcomes) {
		return false
	}
	for i, attempt := range attempts {
		if attempt.Page != pages[i] || attempt.Outcome != outcomes[i] || attempt.ReservedAt.IsZero() {
			return false
		}
	}
	return true
}

func sqliteAttemptCount(r ledger.Receipt) int {
	var total int
	for _, call := range r.Calls {
		total += len(call.Attempts)
	}
	return total
}

func assertSQLiteReceiptRedacted(t *testing.T, r ledger.Receipt) {
	t.Helper()
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	assertSQLiteRedacted(t, "receipt", data)
}

func assertSQLiteFilesRedacted(t *testing.T, path string) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), filepath.Base(path)) {
			continue
		}
		data, err := os.ReadFile(filepath.Join(filepath.Dir(path), entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		assertSQLiteRedacted(t, entry.Name(), data)
	}
}

func assertSQLiteRedacted(t *testing.T, location string, data []byte) {
	t.Helper()
	for _, raw := range []string{sqliteKeyPrefix, sqlitePrivateTitle, sqlitePrivateCheck, sqliteFakeSecret, sqliteDeniedRepo} {
		if bytes.Contains(data, []byte(raw)) {
			t.Errorf("%s contains raw fixture data %q", location, raw)
		}
	}
}
