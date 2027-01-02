//go:build cgo && unix

package main

import (
	"bytes"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/optimm/Purrmit/internal/ledger/sqlite"
)

func TestDemoDatabaseKeepsReceipt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "demo ledger.sqlite")
	var plain, persisted bytes.Buffer
	if err := run([]string{"demo"}, &plain); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"demo", "--db", path}, &persisted); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(persisted.Bytes(), plain.Bytes()) {
		t.Fatal("SQLite and in-memory demos printed different transcripts")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0600 {
		t.Fatalf("ledger mode = %04o, want 0600", mode)
	}

	store, err := sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	receipt, err := store.Receipt(time.Now)
	if err != nil {
		t.Fatal(err)
	}
	if receipt.Version != 2 || receipt.Approver != "Sam" || receipt.Digest == "" || receipt.RootGrantID != "grant-2" ||
		receipt.Used != 3 || receipt.Cap != 6 || receipt.EndReason != "revoked" || len(receipt.Calls) != 5 {
		t.Fatalf("unexpected reopened receipt: %+v", receipt)
	}
	baselineDigest, err := hex.DecodeString(receipt.Baseline.Digest)
	if receipt.Baseline.Version != 1 || err != nil || len(baselineDigest) != 32 || receipt.Baseline.Digest == receipt.Digest {
		t.Errorf("invalid reopened approval baseline: %+v", receipt.Baseline)
	}
	for i, want := range []int{1, 2, 0, 0, 0} {
		if got := len(receipt.Calls[i].Attempts); got != want {
			t.Errorf("call %d attempts = %d, want %d", i+1, got, want)
		}
	}
}

func TestDemoDatabaseRefusesExistingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "existing.sqlite")
	content := []byte("existing data")
	if err := os.WriteFile(path, content, 0600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := run([]string{"demo", "--db", path}, &out); err == nil {
		t.Fatal("demo accepted an existing database path")
	}
	if out.Len() != 0 {
		t.Fatal("demo printed a transcript despite the existing file")
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, content) {
		t.Fatalf("existing file changed to %q", got)
	}
}
