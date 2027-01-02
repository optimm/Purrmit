// Package sqlite implements the single-writer durable ledger for one root grant.
package sqlite

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/optimm/Purrmit/internal/ledger"
	_ "github.com/mattn/go-sqlite3"
)

// Store holds one exclusive SQLite connection from open through close. The
// committed state held in memory also has the process-local result cache.
type Store struct {
	mu       sync.Mutex
	db       *sql.DB
	conn     *sql.Conn
	path     string
	file     os.FileInfo
	failure  error
	state    ledger.State
	checksum [sha256.Size]byte
}

var _ ledger.Store = (*Store)(nil)

// Open opens a ledger or creates one when path does not exist. Recovery
// commits any ambiguous calls before the store can accept transactions.
func Open(path string) (*Store, error) { return open(path, false, false) }

// Create creates a new ledger and fails if path already exists.
func Create(path string) (*Store, error) { return open(path, true, false) }

// OpenExisting opens a ledger without creating a missing database.
func OpenExisting(path string) (*Store, error) { return open(path, false, true) }

// CheckAvailable reports whether the binary can use the durable ledger.
func CheckAvailable() error {
	if !sqliteAvailable {
		return errors.New("SQLite ledger requires a build with CGO enabled")
	}
	if !safeFileChecksAvailable {
		return errors.New("SQLite ledger requires Unix file ownership checks")
	}
	return nil
}

func open(path string, createOnly, existingOnly bool) (*Store, error) {
	if err := CheckAvailable(); err != nil {
		return nil, err
	}
	path, err := databasePath(path)
	if err != nil {
		return nil, fmt.Errorf("resolve ledger path: %w", err)
	}
	file, created, err := prepareDatabase(path, createOnly, existingOnly)
	if err != nil {
		return nil, fmt.Errorf("prepare ledger file: %w", err)
	}
	db, err := sql.Open("sqlite3", databaseURI(path))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	conn, err := db.Conn(context.Background())
	if err != nil {
		return nil, errors.Join(fmt.Errorf("connect to ledger: %w", err), db.Close())
	}
	s := &Store{db: db, conn: conn, path: path, file: file}
	if err := s.initialize(created); err != nil {
		return nil, errors.Join(fmt.Errorf("initialize ledger: %w", err), s.Close())
	}
	return s, nil
}

func (s *Store) initialize(created bool) error {
	if err := verifyDatabase(s.path, s.file); err != nil {
		return err
	}
	if _, err := s.conn.ExecContext(context.Background(), "PRAGMA trusted_schema=OFF"); err != nil {
		return err
	}
	if _, err := s.conn.ExecContext(context.Background(), "PRAGMA fullfsync=ON"); err != nil {
		return err
	}
	tx, err := s.conn.BeginTx(context.Background(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := verifyModes(tx); err != nil {
		return err
	}
	if created {
		if err := createSchema(tx); err != nil {
			return err
		}
	} else {
		if err := verifySchema(tx); err != nil {
			return err
		}
		payload, _, err := readSnapshot(tx)
		if err != nil {
			return err
		}
		s.state, err = decodeSnapshot(payload)
		if err != nil {
			return err
		}
		recoverState(&s.state, time.Now().UTC())
	}
	payload, err := encodeSnapshot(&s.state)
	if err != nil {
		return err
	}
	s.checksum = sha256.Sum256(payload)
	// A write on the pinned connection establishes the exclusive lock for the
	// lifetime of this store, including when recovery did not change the state.
	if created {
		_, err = tx.Exec("INSERT INTO ledger_state (id, payload, checksum) VALUES (1, ?, ?)", payload, s.checksum[:])
	} else {
		err = updateSnapshot(tx, payload, s.checksum)
	}
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return verifyDatabase(s.path, s.file)
}

// Transaction makes fn's changes available only once SQLite commits them. An
// I/O or validation failure disables the handle until it is closed and reopened.
func (s *Store) Transaction(fn func(*ledger.State)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ready(); err != nil {
		return err
	}
	if err := s.transact(fn); err != nil {
		return s.fail(err)
	}
	return nil
}

func (s *Store) transact(fn func(*ledger.State)) error {
	tx, err := s.conn.BeginTx(context.Background(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	payload, err := s.committedSnapshot(tx)
	if err != nil {
		return err
	}
	next, err := decodeSnapshot(payload)
	if err != nil {
		return err
	}
	copyProjectedResults(&s.state, &next)
	fn(&next)
	if err := validateTransition(&s.state, &next); err != nil {
		return err
	}
	payload, err = encodeSnapshot(&next)
	if err != nil {
		return err
	}
	checksum := sha256.Sum256(payload)
	if checksum != s.checksum {
		if err := updateSnapshot(tx, payload, checksum); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.state, s.checksum = next, checksum
	return nil
}

// Receipt returns the last committed state and verifies the backing ledger is
// still available before exposing it.
func (s *Store) Receipt(now func() time.Time) (ledger.Receipt, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ready(); err != nil {
		return ledger.Receipt{}, err
	}
	if _, err := s.committedSnapshot(s.conn); err != nil {
		return ledger.Receipt{}, s.fail(err)
	}
	return s.state.Receipt(now), nil
}

func (s *Store) committedSnapshot(q queryRower) ([]byte, error) {
	payload, checksum, err := readSnapshot(q)
	if err != nil {
		return nil, err
	}
	if checksum != s.checksum {
		return nil, errors.New("ledger changed outside the writer")
	}
	return payload, nil
}

func (s *Store) ready() error {
	if s.conn == nil {
		return errors.New("ledger is closed")
	}
	if s.failure != nil {
		return s.failure
	}
	if err := verifyDatabase(s.path, s.file); err != nil {
		return s.fail(err)
	}
	return nil
}

func (s *Store) fail(err error) error {
	s.failure = fmt.Errorf("ledger unavailable: %w", err)
	s.state = ledger.State{}
	return s.failure
}

// Close drops the process-local result cache and releases the writer lock.
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conn == nil {
		return nil
	}
	err := errors.Join(s.conn.Close(), s.db.Close())
	s.conn, s.db, s.state = nil, nil, ledger.State{}
	return err
}
