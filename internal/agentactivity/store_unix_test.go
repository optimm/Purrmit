//go:build (darwin && !ios) || (linux && !android)

package agentactivity

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func useTestHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	return filepath.Join(home, ".purrmit", activityDir, ledgerFile)
}

func scope(cap int) Session {
	return Session{Agent: "codex", Profile: "pilot", Credential: "public-alias", Action: "api.read",
		Method: "HEAD", Cap: cap, ExpiresAt: time.Now().Add(time.Minute)}
}

func approved(t *testing.T, cap int) string {
	t.Helper()
	id, err := Start(scope(cap))
	if err != nil {
		t.Fatal(err)
	}
	if !ValidID(id) {
		t.Fatalf("invalid generated ID %q", id)
	}
	return id
}

func TestActivityLifecycle(t *testing.T) {
	path := useTestHome(t)
	id := approved(t, 2)

	if err := Finish(id, true, ""); err != ErrNoAttempt {
		t.Fatalf("Finish before Begin = %v", err)
	}
	if err := Begin(id); err != nil {
		t.Fatal(err)
	}
	if err := Begin(id); err != ErrBusy {
		t.Fatalf("replayed Begin = %v", err)
	}
	if err := Finish(id, false, "https://sensitive.example"); err != ErrInvalid {
		t.Fatalf("Finish with an arbitrary reason = %v", err)
	}
	if err := Finish(id, true, ""); err != nil {
		t.Fatal(err)
	}
	if err := Finish(id, true, ""); err != ErrNoAttempt {
		t.Fatalf("replayed Finish = %v", err)
	}
	if err := Check(id); err != nil {
		t.Fatal(err)
	}
	if err := Begin(id); err != nil {
		t.Fatal(err)
	}
	if err := Finish(id, true, ""); err != nil {
		t.Fatal(err)
	}
	if err := Begin(id); err != ErrExhausted {
		t.Fatalf("Begin after exhaustion = %v", err)
	}
	if err := End(id, ""); err != nil {
		t.Fatal(err)
	}

	sessions, err := List()
	if err != nil || len(sessions) != 1 {
		t.Fatalf("List = %v, %v", sessions, err)
	}
	s := sessions[0]
	if s.Status != StatusExhausted || s.Attempts != 2 || len(s.Events) != 5 {
		t.Fatalf("unexpected exhausted activity: %+v", s)
	}
	for i, decision := range []string{"approved", "started", "allowed", "started", "allowed"} {
		if event := s.Events[i]; event.Decision != decision || event.Attempt != (i+1)/2 {
			t.Fatalf("event %d = %+v", i, event)
		}
	}
	data, err := os.ReadFile(path)
	if err != nil || bytes.Contains(data, []byte("sensitive.example")) ||
		!bytes.Contains(data, []byte(`"Credential":"public-alias","Action":"api.read","Method":"HEAD"`)) {
		t.Fatalf("unexpected stored metadata, read error %v", err)
	}
	for path, want := range map[string]os.FileMode{
		path: 0600, filepath.Dir(path): 0700, filepath.Dir(filepath.Dir(path)): 0700,
	} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != want {
			t.Fatalf("mode of %s = %v, want %v", filepath.Base(path), info.Mode().Perm(), want)
		}
	}
}

func TestActivityCrossProcessRevoke(t *testing.T) {
	if id := os.Getenv("PURRMIT_TEST_REVOKE_ID"); id != "" {
		if err := Revoke(id); err != nil {
			t.Fatal(err)
		}
		return
	}
	useTestHome(t)
	id := approved(t, 2)
	if err := Begin(id); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestActivityCrossProcessRevoke$")
	cmd.Env = append(os.Environ(), "PURRMIT_TEST_REVOKE_ID="+id)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("child revoke: %v: %s", err, output)
	}
	for _, action := range []func() error{
		func() error { return Check(id) },
		func() error { return Begin(id) },
		func() error { return Finish(id, true, "") },
		func() error { return Revoke(id) },
	} {
		if err := action(); err != ErrRevoked {
			t.Fatalf("revoked activity returned %v", err)
		}
	}
	if err := End(id, ""); err != nil {
		t.Fatal(err)
	}
	sessions, err := List()
	if err != nil || len(sessions) != 1 || sessions[0].Status != StatusRevoked || sessions[0].Attempts != 1 {
		t.Fatalf("List = %v, %v", sessions, err)
	}
}

func TestActivityConcurrentReservationAndPolling(t *testing.T) {
	useTestHome(t)
	id := approved(t, 1)
	start := make(chan struct{})
	results := make(chan error, 8)
	pollError := make(chan error, 1)
	var group sync.WaitGroup
	for range cap(results) {
		group.Add(1)
		go func() {
			defer group.Done()
			<-start
			results <- Begin(id)
		}()
	}
	go func() {
		<-start
		for range 24 {
			if err := Check(id); err != nil {
				pollError <- err
				return
			}
		}
		pollError <- nil
	}()
	close(start)
	group.Wait()
	close(results)
	reserved := 0
	for err := range results {
		switch err {
		case nil:
			reserved++
		case ErrBusy:
		default:
			t.Fatalf("concurrent reservation returned %v", err)
		}
	}
	if err := <-pollError; err != nil {
		t.Fatalf("concurrent polling returned %v", err)
	}
	if reserved != 1 {
		t.Fatalf("reserved %d times, want 1", reserved)
	}
	if err := Finish(id, false, ReasonProfileChanged); err != nil {
		t.Fatal(err)
	}
	if err := Check(id); err != ErrDenied {
		t.Fatalf("denied activity returned %v", err)
	}
}

func fixture(i int, status string, startedAt time.Time) Session {
	s := scope(1)
	s.ID = fmt.Sprintf("%032x", i)
	s.StartedAt = startedAt
	s.ExpiresAt = startedAt.Add(time.Minute)
	s.Status = status
	s.Events = []Event{{At: startedAt, Decision: "approved", Reason: reasonApproved}}
	if status == StatusClosed {
		s.record(startedAt, "closed", ReasonDisconnected)
	}
	return s
}

func seedLedger(t *testing.T, sessions []Session) {
	t.Helper()
	dir, err := openActivity(true)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(dir)
	if err := writeLedger(dir, sessions); err != nil {
		t.Fatal(err)
	}
}

func TestActivityExpiryIsReadOnlyUntilWrite(t *testing.T) {
	path := useTestHome(t)
	expired := fixture(1, StatusActive, time.Now().UTC().Add(-2*time.Minute))
	expired.Attempts = 1
	expired.record(expired.StartedAt, "started", reasonStarted)
	seedLedger(t, []Session{expired})
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := Check(expired.ID); err != ErrExpired {
		t.Fatalf("Check stale session = %v", err)
	}
	if err := Finish(expired.ID, true, ""); err != ErrExpired {
		t.Fatalf("Finish stale session = %v", err)
	}
	sessions, err := List()
	if err != nil || len(sessions) != 1 || sessions[0].Status != StatusExpired {
		t.Fatalf("List = %v, %v", sessions, err)
	}
	last := sessions[0].Events[2]
	if last.Decision != "expired" || !last.At.Equal(expired.ExpiresAt) {
		t.Fatalf("expiry event = %+v", last)
	}
	after, err := os.Stat(path)
	if err != nil || !os.SameFile(before, after) {
		t.Fatalf("read-only checks rewrote the ledger: %v", err)
	}
	approved(t, 1)
	dir, err := openActivity(false)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(dir)
	persisted, err := readLedger(dir)
	if err != nil || len(persisted) != 2 || persisted[1].Status != StatusExpired {
		t.Fatalf("persisted sessions = %v, %v", persisted, err)
	}
}

func TestActivityBounds(t *testing.T) {
	useTestHome(t)
	now := time.Now().UTC()
	sessions := make([]Session, 0, maxTerminal+maxActive)
	for i := range maxTerminal {
		sessions = append(sessions, fixture(i, StatusClosed, now.Add(-time.Minute+time.Duration(i)*time.Millisecond)))
	}
	for i := range maxActive {
		sessions = append(sessions, fixture(maxTerminal+i, StatusActive, now.Add(-time.Second)))
	}
	// The last active session started before all the terminal sessions.
	longRunning := &sessions[len(sessions)-1]
	*longRunning = fixture(maxTerminal+maxActive-1, StatusActive, now.Add(-5*time.Minute))
	longRunning.ExpiresAt = now.Add(5 * time.Minute)
	seedLedger(t, sessions)
	if _, err := Start(scope(1)); err != ErrCapacity {
		t.Fatalf("Start at active capacity = %v", err)
	}
	if err := Revoke(longRunning.ID); err != nil {
		t.Fatal(err)
	}
	id := approved(t, 1)
	listed, err := List()
	if err != nil || len(listed) != maxTerminal+maxActive || listed[0].ID != id {
		t.Fatalf("List after prune has %d sessions, error %v", len(listed), err)
	}
	if err := Check(longRunning.ID); err != ErrRevoked {
		t.Fatalf("recently revoked long-running session returned %v", err)
	}
	if err := Check(sessions[0].ID); err != ErrNotFound {
		t.Fatalf("oldest terminal session returned %v", err)
	}
}

func TestActivityRejectsUnsafeStorage(t *testing.T) {
	for _, name := range []string{"symlink", "hard link", "permissive directory", "permissive file", "invalid JSON", "unknown field", "wrong field case", "invalid lifecycle"} {
		t.Run(name, func(t *testing.T) {
			path := useTestHome(t)
			id := approved(t, 1)
			var err error
			switch name {
			case "symlink", "hard link":
				other := filepath.Join(filepath.Dir(path), "other.json")
				err = os.Rename(path, other)
				if err == nil && name == "symlink" {
					err = os.Symlink(other, path)
				} else if err == nil {
					err = os.Link(other, path)
				}
			case "permissive directory":
				err = os.Chmod(filepath.Dir(path), 0755)
			case "permissive file":
				err = os.Chmod(path, 0644)
			case "invalid JSON":
				err = os.WriteFile(path, []byte("sensitive.invalid"), 0600)
			case "unknown field", "wrong field case", "invalid lifecycle":
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				switch name {
				case "unknown field":
					data = bytes.Replace(data, []byte(`"ID":`), []byte(`"URL":"sensitive.invalid","ID":`), 1)
				case "wrong field case":
					data = bytes.Replace(data, []byte(`"ID":`), []byte(`"id":`), 1)
				case "invalid lifecycle":
					data = bytes.Replace(data, []byte(`"Attempts":0`), []byte(`"Attempts":1`), 1)
				}
				if err := os.WriteFile(path, data, 0600); err != nil {
					t.Fatal(err)
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := Check(id); !errors.Is(err, ErrUnavailable) {
				t.Fatalf("Check unsafe ledger = %v", err)
			}
			if err := Begin(id); !errors.Is(err, ErrUnavailable) {
				t.Fatalf("Begin with unsafe ledger = %v", err)
			}
		})
	}
}

func TestActivityLargestSnapshotFitsReadLimit(t *testing.T) {
	path := useTestHome(t)
	now := time.Now().UTC()
	sessions := make([]Session, 0, maxTerminal+maxActive)
	for i := range maxTerminal + maxActive {
		s := fixture(i, StatusActive, now.Add(-time.Second))
		s.Profile = strings.Repeat("p", 63)
		s.Credential = strings.Repeat("c", 63)
		s.Cap = maxCap
		for j := range maxCap {
			s.Attempts++
			s.record(now, "started", reasonStarted)
			if j < maxCap-1 {
				s.record(now, "allowed", reasonAllowed)
			}
		}
		if i < maxTerminal {
			s.record(now, "denied", ReasonUpstreamUnavailable)
			s.Status = StatusDenied
		}
		sessions = append(sessions, s)
	}
	seedLedger(t, sessions)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() > maxBytes {
		t.Fatalf("snapshot of %d bytes exceeded read limit of %d", info.Size(), maxBytes)
	}
	result, err := List()
	if err != nil || len(result) != len(sessions) {
		t.Fatalf("largest snapshot returned %d sessions, error %v", len(result), err)
	}
}
