//go:build !cgo

package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestServeRequiresCGO(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("Unix human control is supported on macOS and Linux")
	}
	dir, err := os.MkdirTemp("/tmp", "asec-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Remove(dir); err != nil {
			t.Error(err)
		}
	})
	var out bytes.Buffer
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	err = runContext(ctx, []string{"--state", dir, "serve", "--repo", "acme/widget", "--pr", "42"}, &out)
	if err == nil || !strings.Contains(err.Error(), "CGO") || out.Len() != 0 {
		t.Fatalf("expected a cgo requirement error, got %v and output %q", err, out.String())
	}
}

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
