package sqlite

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
)

const (
	applicationID = 0x41534c31 // ASL1
	schemaVersion = 1
	schema        = `CREATE TABLE ledger_state (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	payload BLOB NOT NULL,
	checksum BLOB NOT NULL CHECK (length(checksum) = 32)
) STRICT`
)

type queryRower interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func readSnapshot(q queryRower) ([]byte, [sha256.Size]byte, error) {
	var payload, saved []byte
	if err := q.QueryRowContext(context.Background(), "SELECT payload, checksum FROM ledger_state WHERE id = 1").Scan(&payload, &saved); err != nil {
		return nil, [sha256.Size]byte{}, err
	}
	checksum := sha256.Sum256(payload)
	if !bytes.Equal(checksum[:], saved) {
		return nil, [sha256.Size]byte{}, errors.New("ledger snapshot checksum mismatch")
	}
	return payload, checksum, nil
}

func updateSnapshot(tx *sql.Tx, payload []byte, checksum [sha256.Size]byte) error {
	result, err := tx.Exec("UPDATE ledger_state SET payload = ?, checksum = ? WHERE id = 1", payload, checksum[:])
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return errors.New("ledger snapshot row is missing")
	}
	return nil
}

func verifyModes(tx *sql.Tx) error {
	var journal, locking string
	var synchronous int
	if err := tx.QueryRow("PRAGMA journal_mode").Scan(&journal); err != nil {
		return err
	}
	if err := tx.QueryRow("PRAGMA locking_mode").Scan(&locking); err != nil {
		return err
	}
	if err := tx.QueryRow("PRAGMA synchronous").Scan(&synchronous); err != nil {
		return err
	}
	if journal != "delete" || locking != "exclusive" || synchronous != 3 {
		return errors.New("ledger requires a rollback journal, exclusive locking, and extra synchronization")
	}
	return nil
}

func createSchema(tx *sql.Tx) error {
	for _, statement := range []string{
		schema,
		fmt.Sprintf("PRAGMA application_id = %d", applicationID),
		fmt.Sprintf("PRAGMA user_version = %d", schemaVersion),
	} {
		if _, err := tx.Exec(statement); err != nil {
			return err
		}
	}
	return nil
}

func verifySchema(tx *sql.Tx) error {
	var app, version int
	if err := tx.QueryRow("PRAGMA application_id").Scan(&app); err != nil {
		return err
	}
	if err := tx.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if app != applicationID || version != schemaVersion {
		return errors.New("unrecognized ledger database or schema version")
	}
	var definition string
	var objects int
	if err := tx.QueryRow("SELECT count(*) FROM sqlite_schema").Scan(&objects); err != nil {
		return err
	}
	if err := tx.QueryRow("SELECT sql FROM sqlite_schema WHERE type = 'table' AND name = 'ledger_state'").Scan(&definition); err != nil {
		return err
	}
	if objects != 1 || definition != schema {
		return errors.New("invalid ledger schema")
	}
	var integrity string
	if err := tx.QueryRow("PRAGMA quick_check(1)").Scan(&integrity); err != nil {
		return err
	}
	if integrity != "ok" {
		return errors.New("ledger integrity check failed")
	}
	return nil
}
