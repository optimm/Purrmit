//go:build !cgo

package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDemoDatabaseRequiresCGO(t *testing.T) {
	path := filepath.Join(t.TempDir(), "demo.sqlite")
	var out bytes.Buffer
	err := run([]string{"demo", "--db", path}, &out)
	if err == nil || !strings.Contains(err.Error(), "CGO") {
		t.Fatalf("expected a cgo requirement error, got %v", err)
	}
	if out.Len() != 0 {
		t.Fatal("SQLite demo fell back to in-memory output")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("database path should be absent, got %v", err)
	}
}
