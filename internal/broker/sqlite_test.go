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

	"agent-security/internal/broker"
	"agent-security/internal/github"
	"agent-security/internal/ledger"
	"agent-security/internal/ledger/sqlite"
	"agent-security/internal/plan"
)

const (
	sqliteCrashPathEnv = "AGENT_SECURITY_TEST_CRASH_SQLITE_DB"
	sqliteCrashExit    = 73
	sqliteKeyPrefix    = "raw-idempotency-key-sqlite-"
	sqlitePrivateTitle = "private SQLite metadata title"
	sqlitePrivateCheck = "private SQLite check name"
	sqliteFakeSecret   = "github-installation-token-sqlite-test-sentinel"
	sqliteDeniedRepo   = "private-sqlite-denied-repository/widget"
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
