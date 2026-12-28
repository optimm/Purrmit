//go:build unix

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestReadVaultKey(t *testing.T) {
	dir := t.TempDir()
	valid := filepath.Join(dir, "valid.pem")
	want := bytes.Repeat([]byte("A"), maxVaultKeyBytes)
	if err := os.WriteFile(valid, want, 0600); err != nil {
		t.Fatal(err)
	}
	got, err := readVaultKey(valid)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("could not read the bounded file, got %d bytes and %v", len(got), err)
	}
	link := filepath.Join(dir, "link.pem")
	if err := os.Symlink(valid, link); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(dir, "fifo.pem")
	if err := syscall.Mkfifo(fifo, 0600); err != nil {
		t.Fatal(err)
	}
	tooLarge := filepath.Join(dir, "oversize.pem")
	if err := os.WriteFile(tooLarge, make([]byte, maxVaultKeyBytes+1), 0600); err != nil {
		t.Fatal(err)
	}
	empty := filepath.Join(dir, "empty.pem")
	if err := os.WriteFile(empty, nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{dir, link, fifo, tooLarge, empty, filepath.Join(dir, "missing.pem")} {
		if got, err := readVaultKey(path); got != nil || err != errVaultFile {
			t.Errorf("unsupported file %q returned %d bytes, %v", filepath.Base(path), len(got), err)
		}
	}
}
