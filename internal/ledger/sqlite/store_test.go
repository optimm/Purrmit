//go:build cgo && unix

package sqlite

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/optimm/Purrmit/internal/ledger"
	"github.com/optimm/Purrmit/internal/plan"
	"github.com/mattn/go-sqlite3"
)

var approvedAt = time.Date(2026, time.January, 3, 12, 0, 0, 0, time.UTC)

func testRoot(t *testing.T) *ledger.Root {
	t.Helper()
	p := plan.Plan{
		Schema: "v1", Service: "github", Creator: "operator",
		Resource: plan.Resource{Repo: "demo/repo", PR: 4},
		Duration: time.Hour, Deadline: approvedAt.Add(time.Hour), Cap: 3,
		Roles: []plan.Role{
			{ID: plan.Coordinator, Delegate: []string{plan.PRRead}},
			{ID: plan.PRReader, Parent: plan.Coordinator, Perform: []string{plan.PRRead}},
		},
		Actions: []plan.Action{{Name: plan.PRRead, Version: "v1", Fields: []string{"title"}}},
	}
	policy := plan.Policy{
		Human: p.Creator, Resource: p.Resource, HumanDelegate: []string{plan.PRRead},
		Roles: p.Roles, Actions: p.Actions, MaxDuration: time.Hour, MaxCap: 4,
	}
	store := plan.NewStore()
	previous := p
	previous.Deadline = approvedAt
	prior, err := store.Preview(previous, policy, approvedAt.Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Approve(prior.Version, prior.Digest, policy.Human, policy, approvedAt.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	preview, err := store.Preview(p, policy, approvedAt)
	if err != nil {
		t.Fatal(err)
	}
	approval, err := store.Approve(preview.Version, preview.Digest, policy.Human, policy, approvedAt)
	if err != nil {
		t.Fatal(err)
	}
	approved, version, digest, human, err := approval.Consume(approvedAt)
	if err != nil {
		t.Fatal(err)
	}
	return &ledger.Root{
		ID: "grant-2", Version: version, Digest: digest, Baseline: approval.Baseline(), Approver: human,
		ApprovedAt: approval.ApprovedAt(), Plan: approved,
		Grants: map[string]ledger.Grant{
			plan.Coordinator: {ID: "grant-2-coordinator", ParentID: "grant-2"},
			plan.PRReader:    {ID: "grant-2-pr-reader", ParentID: "grant-2-coordinator"},
		},
		Claims: make(map[ledger.CallKey]ledger.Claim),
	}
}

func testClaimKey(raw string) ledger.CallKey {
	digest := sha256.Sum256([]byte(raw))
	return ledger.CallKey{ActorID: plan.PRReader, Key: hex.EncodeToString(digest[:])}
}

func commit(t *testing.T, store *Store, fn func(*ledger.State)) {
	t.Helper()
	if err := store.Transaction(fn); err != nil {
		t.Fatal(err)
	}
}

func TestRecoveryPreservesUsageAndOnlyCachesProjectedResultsInMemory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ledger.db")
	s, err := Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	titleSecret := "PROJECTED-TITLE-MUST-STAY-IN-MEMORY"
	checkSecret := "PROJECTED-CHECK-MUST-STAY-IN-MEMORY"
	rawKey := "RAW-IDEMPOTENCY-KEY-MUST-STAY-IN-MEMORY"
	okKey := testClaimKey(rawKey)
	activeKey := testClaimKey("active")
	deniedKey := testClaimKey("denied")
	commit(t, s, func(state *ledger.State) {
		root := testRoot(t)
		root.Pin, root.Used = strings.Repeat("e", 40), 3
		revoked := approvedAt.Add(5 * time.Minute)
		root.RevokedAt = &revoked
		state.Root = root
		root.Claims[okKey] = ledger.Claim{Result: &ledger.Result{
			Decision: "ok", Reason: "allowed", PR: &ledger.PR{Title: &titleSecret},
			Checks: []ledger.Check{{Name: &checkSecret}},
		}}
		root.Claims[activeKey] = ledger.Claim{}
		root.Claims[deniedKey] = ledger.Claim{Result: &ledger.Result{Decision: "denied", Reason: "action_not_allowed"}}
		call := ledger.CallReceipt{
			ActorID: plan.PRReader, GrantID: "grant-2-pr-reader", Action: plan.PRRead, Resource: root.Plan.Resource,
			Pin: root.Pin, Used: 1, EndTime: root.Plan.Deadline, FinishedAt: approvedAt,
			Decision: "ok", Reason: "allowed",
			Attempts: []ledger.Attempt{{Page: 1, Outcome: "response", ReservedAt: approvedAt, FinishedAt: approvedAt}},
		}
		active := call
		active.Decision, active.Reason, active.FinishedAt, active.Used = "in_progress", "call_in_progress", time.Time{}, 3
		active.Attempts = []ledger.Attempt{
			{Page: 1, Outcome: "retryable_error", ReservedAt: approvedAt, FinishedAt: approvedAt},
			{Page: 1, Outcome: "reserved", ReservedAt: approvedAt},
		}
		replay := call
		replay.Decision, replay.Reason, replay.Attempts, replay.Replay = "in_progress", "call_in_progress", nil, true
		state.Calls = []ledger.CallReceipt{call, active, replay}
	})
	commit(t, s, func(state *ledger.State) {
		result := state.Root.Claims[okKey].Result
		if result.PR == nil || *result.PR.Title != titleSecret || *result.Checks[0].Name != checkSecret {
			t.Fatal("live result cache did not retain projected data")
		}
	})
	files, err := filepath.Glob(path + "*")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{titleSecret, checkSecret, rawKey} {
			if bytes.Contains(data, []byte(secret)) {
				t.Fatalf("sensitive value appeared in %s", filepath.Base(file))
			}
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	receipt, err := s.Receipt(func() time.Time { return approvedAt })
	if err != nil {
		t.Fatal(err)
	}
	if receipt.Used != 3 || receipt.Cap != 3 || !receipt.ApprovedAt.Equal(approvedAt) || receipt.Baseline != testRoot(t).Baseline ||
		receipt.EndReason != "revoked" || receipt.Pin != strings.Repeat("e", 40) {
		t.Fatalf("receipt lost root state: %+v", receipt)
	}
	if receipt.Calls[0].Decision != "ok" || receipt.Calls[2].Decision != "in_progress" || !receipt.Calls[2].Replay {
		t.Fatalf("completed or replay audit changed: %+v", receipt.Calls)
	}
	active := receipt.Calls[1]
	if active.Decision != "unknown" || active.Reason != "dispatch_uncertain" || active.FinishedAt.IsZero() ||
		active.Attempts[0].Outcome != "retryable_error" || active.Attempts[1].Outcome != "unknown" ||
		active.Attempts[1].Reason != "dispatch_uncertain" || active.Attempts[1].FinishedAt.IsZero() {
		t.Fatalf("wrong restart recovery: %+v", active)
	}
	commit(t, s, func(state *ledger.State) {
		claims := state.Root.Claims
		if ok := claims[okKey].Result; ok.Decision != "unknown" || ok.Reason != "result_unavailable" || ok.PR != nil || len(ok.Checks) != 0 {
			t.Fatalf("completed result was recovered incorrectly: %+v", ok)
		}
		if active := claims[activeKey].Result; active.Decision != "unknown" || active.Reason != "dispatch_uncertain" {
			t.Fatalf("ambiguous claim was recovered incorrectly: %+v", active)
		}
		if denied := claims[deniedKey].Result; denied.Decision != "denied" || denied.Reason != "action_not_allowed" {
			t.Fatalf("denied result was recovered incorrectly: %+v", denied)
		}
	})
}

func TestExclusiveWriterAndLiteralFilename(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ledger?mode=memory&cache=shared#fragment%2F.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("literal ledger file has wrong permissions or is missing: %v", err)
	}
	if competing, err := Open(path); err == nil {
		competing.Close()
		t.Fatal("second open succeeded")
	}
	subprocess := exec.Command(os.Args[0], "-test.run=^TestWriterLockHelper$")
	subprocess.Env = append(os.Environ(), "LEDGER_SQLITE_LOCK_TEST_PATH="+path)
	if output, err := subprocess.CombinedOutput(); err != nil {
		t.Fatalf("independent writer check failed: %v\n%s", err, output)
	}
	if _, err := Create(path); !errors.Is(err, os.ErrExist) {
		t.Fatalf("Create on existing DB returned %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if competing, err := Open(path); err == nil {
		competing.Close()
		t.Fatal("reopened ledger failed to hold the writer lock")
	}
}

func TestWriterLockHelper(t *testing.T) {
	path := os.Getenv("LEDGER_SQLITE_LOCK_TEST_PATH")
	if path == "" {
		return
	}
	if competing, err := Open(path); err == nil {
		competing.Close()
		t.Fatal("second process opened the writer")
	}
}

func TestDatabaseFilesFailClosed(t *testing.T) {
	directory := t.TempDir()
	target := filepath.Join(directory, "target")
	for _, test := range []struct {
		name string
		make func(string) error
	}{
		{"empty existing file", func(path string) error { return os.WriteFile(path, nil, 0600) }},
		{"malformed SQLite file", func(path string) error { return os.WriteFile(path, []byte("invalid SQLite"), 0600) }},
		{"public file", func(path string) error { return os.WriteFile(path, nil, 0644) }},
		{"symlink", func(path string) error { return os.Symlink(target, path) }},
		{"symlink journal", func(path string) error { return os.Symlink(target, path+"-journal") }},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "ledger.db")
			if err := test.make(path); err != nil {
				t.Fatal(err)
			}
			if s, err := Open(path); err == nil {
				s.Close()
				t.Fatal("open accepted unsafe or invalid ledger state")
			}
			if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("unsafe open touched the symlink target: %v", err)
			}
		})
	}
}

func TestCorruptSnapshotSchemaOrAccountingCannotReopen(t *testing.T) {
	for _, test := range []string{"missing row", "wrong version", "bad checksum", "unreconciled usage", "altered approved cap"} {
		t.Run(test, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "ledger.db")
			s, err := Open(path)
			if err != nil {
				t.Fatal(err)
			}
			commit(t, s, func(state *ledger.State) { state.Root = testRoot(t) })
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			db, err := sql.Open("sqlite3", path)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			switch test {
			case "missing row":
				_, err = db.Exec("DELETE FROM ledger_state")
			case "wrong version":
				_, err = db.Exec("PRAGMA user_version = 99")
			case "bad checksum":
				_, err = db.Exec("UPDATE ledger_state SET checksum = zeroblob(32)")
			case "unreconciled usage", "altered approved cap":
				var payload []byte
				if err := db.QueryRow("SELECT payload FROM ledger_state").Scan(&payload); err != nil {
					t.Fatal(err)
				}
				original := payload
				if test == "unreconciled usage" {
					payload = bytes.Replace(payload, []byte(`"Used":0`), []byte(`"Used":1`), 1)
				} else {
					payload = bytes.Replace(payload, []byte(`"Cap":3`), []byte(`"Cap":4`), 1)
				}
				if bytes.Equal(payload, original) {
					t.Fatal("fixture did not corrupt the ledger")
				}
				sum := sha256.Sum256(payload)
				_, err = db.Exec("UPDATE ledger_state SET payload = ?, checksum = ?", payload, sum[:])
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			if reopened, err := Open(path); err == nil {
				reopened.Close()
				t.Fatal("opened a corrupt ledger")
			}
		})
	}
}

func TestFailedCommitDisablesHandleAndDoesNotPublishChanges(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ledger.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.conn.Raw(func(driver any) error {
		driver.(*sqlite3.SQLiteConn).RegisterCommitHook(func() int { return 1 })
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.Transaction(func(state *ledger.State) { state.Root = testRoot(t) }); err == nil {
		t.Fatal("failed SQLite COMMIT reported success")
	}
	if _, err := s.Receipt(time.Now); err == nil {
		t.Fatal("failed handle exposed a receipt")
	}
	if err := s.Transaction(func(*ledger.State) { t.Fatal("failed handle invoked authorization") }); err == nil {
		t.Fatal("failed handle accepted another transaction")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.Transaction(func(*ledger.State) { t.Fatal("closed handle invoked authorization") }); err == nil {
		t.Fatal("closed handle accepted a transaction")
	}
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	receipt, err := s.Receipt(time.Now)
	if err != nil || receipt.RootGrantID != "" {
		t.Fatalf("failed COMMIT was published: %+v, %v", receipt, err)
	}
}
