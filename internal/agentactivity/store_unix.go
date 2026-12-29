//go:build (darwin && !ios) || (linux && !android)

package agentactivity

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"time"

	"golang.org/x/sys/unix"
)

const (
	activityDir = "activity"
	ledgerFile  = "ledger.json"
	pendingFile = ".pending"
	maxBytes    = 512 * 1024
	lockTimeout = 250 * time.Millisecond
)

const directoryFlags = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC

// Start publishes an approved session and returns its generated ID.
func Start(s Session) (string, error) {
	if !validScope(s) || s.ExpiresAt.IsZero() {
		return "", ErrInvalid
	}
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return "", ErrUnavailable
	}
	s.ID = hex.EncodeToString(id[:])
	err := update(true, func(sessions []Session, now time.Time) ([]Session, error) {
		s.StartedAt = now
		s.ExpiresAt = s.ExpiresAt.UTC()
		s.Status = StatusActive
		s.Attempts = 0
		s.Events = []Event{{At: now, Decision: "approved", Reason: reasonApproved}}
		if !validSession(s) {
			return nil, ErrInvalid
		}
		active := 0
		for _, existing := range sessions {
			if existing.ID == s.ID {
				return nil, ErrUnavailable
			}
			if existing.Status == StatusActive {
				active++
			}
		}
		if active >= maxActive {
			return nil, ErrCapacity
		}
		return append(sessions, s), nil
	})
	if err != nil {
		return "", err
	}
	return s.ID, nil
}

// Check reports whether the session is active at the time of the check.
func Check(id string) error {
	if !ValidID(id) {
		return ErrInvalid
	}
	sessions, err := currentSessions()
	if err != nil {
		return err
	}
	for _, s := range sessions {
		if s.ID == id {
			return s.statusError()
		}
	}
	return ErrNotFound
}

// Begin atomically charges and records an attempt before dispatch.
func Begin(id string) error {
	return change(id, func(s *Session, now time.Time) error {
		if s.pending() {
			return ErrBusy
		}
		s.Attempts++
		s.record(now, "started", reasonStarted)
		return nil
	})
}

// Finish records the decision for the outstanding attempt.
func Finish(id string, allowed bool, reason string) error {
	if allowed {
		if reason != "" && reason != reasonAllowed {
			return ErrInvalid
		}
		reason = reasonAllowed
	} else {
		if reason == "" {
			reason = ReasonUpstreamUnavailable
		}
		if !validDeniedReason(reason) {
			return ErrInvalid
		}
	}
	return change(id, func(s *Session, now time.Time) error {
		if !s.pending() {
			return ErrNoAttempt
		}
		if allowed {
			s.record(now, "allowed", reason)
			if s.Attempts == s.Cap {
				s.Status = StatusExhausted
			}
		} else {
			s.record(now, "denied", reason)
			s.Status = StatusDenied
		}
		return nil
	})
}

// Revoke terminates an active session and invalidates any pending attempt.
func Revoke(id string) error {
	return change(id, func(s *Session, now time.Time) error {
		s.record(now, "revoked", reasonRevoked)
		s.Status = StatusRevoked
		return nil
	})
}

// End closes a session. A terminal session stays unchanged.
func End(id string, reason string) error {
	if reason == "" {
		reason = ReasonDisconnected
	}
	if !validEndReason(reason) {
		return ErrInvalid
	}
	err := change(id, func(s *Session, now time.Time) error {
		s.record(now, "closed", reason)
		s.Status = StatusClosed
		return nil
	})
	switch err {
	case ErrRevoked, ErrExpired, ErrExhausted, ErrDenied, ErrClosed:
		return nil
	default:
		return err
	}
}

// List returns newest sessions first and derives expiry without rewriting the ledger.
func List() ([]Session, error) {
	sessions, err := currentSessions()
	if err != nil {
		return nil, err
	}
	return retain(sessions), nil
}

func currentSessions() ([]Session, error) {
	dir, err := openActivity(false)
	if err == ErrNotFound {
		return []Session{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer unix.Close(dir)
	sessions, err := readLedger(dir)
	if err != nil {
		return nil, err
	}
	if err := expire(sessions, time.Now().UTC()); err != nil {
		return nil, err
	}
	return sessions, nil
}

func change(id string, fn func(*Session, time.Time) error) error {
	if !ValidID(id) {
		return ErrInvalid
	}
	return update(false, func(sessions []Session, now time.Time) ([]Session, error) {
		for i := range sessions {
			s := &sessions[i]
			if s.ID != id {
				continue
			}
			if err := s.statusError(); err != nil {
				return nil, err
			}
			if err := fn(s, now); err != nil {
				return nil, err
			}
			if !validSession(*s) {
				return nil, ErrUnavailable
			}
			return sessions, nil
		}
		return nil, ErrNotFound
	})
}

func update(create bool, fn func([]Session, time.Time) ([]Session, error)) error {
	dir, err := openActivity(create)
	if err != nil {
		return err
	}
	defer unix.Close(dir)
	if err := lock(dir); err != nil {
		return err
	}
	sessions, err := readLedger(dir)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	if err := expire(sessions, now); err != nil {
		return err
	}
	sessions, err = fn(sessions, now)
	if err != nil {
		return err
	}
	return writeLedger(dir, retain(sessions))
}

func expire(sessions []Session, now time.Time) error {
	for i := range sessions {
		s := &sessions[i]
		if s.Status != StatusActive {
			continue
		}
		if now.Before(s.Events[len(s.Events)-1].At) {
			return ErrUnavailable
		}
		if !now.Before(s.ExpiresAt) {
			s.Status = StatusExpired
			s.record(s.ExpiresAt, "expired", reasonExpired)
		}
	}
	return nil
}

func retain(sessions []Session) []Session {
	terminal := 0
	for _, s := range sessions {
		if s.Status != StatusActive {
			terminal++
		}
	}
	if terminal > maxTerminal {
		newestFirst(sessions, func(s Session) time.Time { return s.Events[len(s.Events)-1].At })
		retained := sessions[:0]
		terminal = 0
		for _, s := range sessions {
			if s.Status != StatusActive {
				if terminal == maxTerminal {
					continue
				}
				terminal++
			}
			retained = append(retained, s)
		}
		sessions = retained
	}
	newestFirst(sessions, func(s Session) time.Time { return s.StartedAt })
	return sessions
}

func newestFirst(sessions []Session, timestamp func(Session) time.Time) {
	sort.Slice(sessions, func(i, j int) bool {
		left, right := timestamp(sessions[i]), timestamp(sessions[j])
		if left.Equal(right) {
			return sessions[i].ID > sessions[j].ID
		}
		return left.After(right)
	})
}

func lock(dir int) error {
	deadline := time.Now().Add(lockTimeout)
	for {
		err := unix.Flock(dir, unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			return nil
		}
		if (err != unix.EWOULDBLOCK && err != unix.EINTR) || !time.Now().Before(deadline) {
			return ErrUnavailable
		}
		time.Sleep(time.Millisecond)
	}
}

func openActivity(create bool) (int, error) {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return -1, ErrUnavailable
	}
	homeFD, err := unix.Open(filepath.Clean(home), directoryFlags, 0)
	if err != nil {
		return -1, ErrUnavailable
	}
	defer unix.Close(homeFD)
	var homeStat unix.Stat_t
	if err := unix.Fstat(homeFD, &homeStat); err != nil || homeStat.Uid != uint32(os.Geteuid()) || homeStat.Mode&0022 != 0 {
		return -1, ErrUnavailable
	}
	root, err := privateDirectory(homeFD, ".purrmit", create)
	if err != nil {
		return -1, err
	}
	defer unix.Close(root)
	return privateDirectory(root, activityDir, create)
}

func privateDirectory(parent int, name string, create bool) (int, error) {
	if create {
		if err := unix.Mkdirat(parent, name, 0700); err != nil && !errors.Is(err, unix.EEXIST) {
			return -1, ErrUnavailable
		}
	}
	fd, err := unix.Openat(parent, name, directoryFlags, 0)
	if errors.Is(err, unix.ENOENT) {
		return -1, ErrNotFound
	}
	if err != nil {
		return -1, ErrUnavailable
	}
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil || stat.Uid != uint32(os.Geteuid()) || stat.Mode&07777 != 0700 {
		unix.Close(fd)
		return -1, ErrUnavailable
	}
	return fd, nil
}

func readLedger(dir int) ([]Session, error) {
	fd, err := unix.Openat(dir, ledgerFile, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ENOENT) {
		return []Session{}, nil
	}
	if err != nil {
		return nil, ErrUnavailable
	}
	file := os.NewFile(uintptr(fd), ledgerFile)
	defer file.Close()
	var stat unix.Stat_t
	// A concurrent atomic replacement can unlink the snapshot after it is opened.
	if err := unix.Fstat(fd, &stat); err != nil || stat.Uid != uint32(os.Geteuid()) ||
		stat.Mode&(unix.S_IFMT|07777) != unix.S_IFREG|0600 || stat.Nlink > 1 || stat.Size > maxBytes {
		return nil, ErrUnavailable
	}
	data, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil || len(data) > maxBytes {
		return nil, ErrUnavailable
	}
	var sessions []Session
	if err := json.Unmarshal(data, &sessions); err != nil || sessions == nil || !validLedger(sessions) {
		return nil, ErrUnavailable
	}
	// Canonical field casing, order, and uniqueness keep the on-disk schema exact.
	var compact bytes.Buffer
	if err := json.Compact(&compact, data); err != nil {
		return nil, ErrUnavailable
	}
	canonical, err := json.Marshal(sessions)
	if err != nil || !bytes.Equal(compact.Bytes(), canonical) {
		return nil, ErrUnavailable
	}
	return sessions, nil
}

func validLedger(sessions []Session) bool {
	if len(sessions) > maxTerminal+maxActive {
		return false
	}
	seen := make(map[string]bool, len(sessions))
	active := 0
	for _, s := range sessions {
		if seen[s.ID] || !validSession(s) {
			return false
		}
		seen[s.ID] = true
		if s.Status == StatusActive {
			active++
		}
	}
	return active <= maxActive && len(sessions)-active <= maxTerminal
}

func writeLedger(dir int, sessions []Session) error {
	if err := unix.Unlinkat(dir, pendingFile, 0); err != nil && !errors.Is(err, unix.ENOENT) {
		return ErrUnavailable
	}
	fd, err := unix.Openat(dir, pendingFile, unix.O_CREAT|unix.O_EXCL|unix.O_WRONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return ErrUnavailable
	}
	defer unix.Unlinkat(dir, pendingFile, 0)
	file := os.NewFile(uintptr(fd), pendingFile)
	err = writeSnapshot(file, sessions)
	closeErr := file.Close()
	if err != nil || closeErr != nil {
		return ErrUnavailable
	}
	if err := unix.Renameat(dir, pendingFile, dir, ledgerFile); err != nil {
		return ErrUnavailable
	}
	if err := unix.Fsync(dir); err != nil {
		return ErrUnavailable
	}
	return nil
}

func writeSnapshot(file *os.File, sessions []Session) error {
	if err := file.Chmod(0600); err != nil {
		return err
	}
	if err := json.NewEncoder(file).Encode(sessions); err != nil {
		return err
	}
	return file.Sync()
}
