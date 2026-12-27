//go:build cgo && ((darwin && !ios) || (linux && !android))

package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestHumanControlRoundTrip(t *testing.T) {
	// Use a short path for the Unix socket address limit.
	dir, err := os.MkdirTemp("/tmp", "asec-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	var startup bytes.Buffer
	stop := startTestBroker(t, dir, &startup)
	command := func(args ...string) string {
		t.Helper()
		var out bytes.Buffer
		if err := run(append([]string{"--state", dir}, args...), &out); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		return out.String()
	}

	preview := command("plan", "preview", "--repo", "acme/widget", "--pr", "42", "--duration", "5m", "--cap", "4", "--checks")
	assertContains(t, preview, "Plan version 1 for acme/widget PR #42", "github.checks.list", "GitHub mode is offline fixture.")
	_, digestLine, _ := strings.Cut(preview, "SHA-256 digest ")
	digest, _, _ := strings.Cut(digestLine, "\n")
	if !validDigest(digest) {
		t.Fatalf("preview did not show a digest:\n%s", preview)
	}
	assertContains(t, command("plan", "approve", "1", "--digest", digest), "Grant grant-1", "Status active", "Shared usage 0 of 4 upstream requests")
	assertContains(t, command("receipt", "show", "grant-1"), "Status active", "No calls recorded")
	assertContains(t, command("grant", "revoke", "grant-1"), "Status revoked")
	stop()
	assertContains(t, startup.String(), "Starting broker for acme/widget PR #42 as uid-"+strconv.Itoa(os.Geteuid()), "Run plan preview in a second terminal", "Press Ctrl-C to stop")
	startTestBroker(t, dir, io.Discard)
	assertContains(t, command("receipt", "show", "grant-1"), "Status revoked", "SHA-256 digest "+digest)
}

func TestLiveGitHubAppHumanControlRoundTrip(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "asec-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	var startup bytes.Buffer
	stop := startTestBroker(t, dir, &startup,
		"--runtime-image", "sha256:"+strings.Repeat("ab", 32), "--docker-socket", filepath.Join(dir, "docker.sock"),
		"--github-app-id", "101", "--github-installation-id", "202", "--github-repository-id", "303")
	command := func(args ...string) string {
		t.Helper()
		var out bytes.Buffer
		if err := run(append([]string{"--state", dir}, args...), &out); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		return out.String()
	}
	const mode = "GitHub mode is live GitHub App (App ID 101, installation ID 202, repository ID 303)."
	preview := command("plan", "preview", "--repo", "acme/widget", "--pr", "42", "--duration", "5m", "--cap", "4")
	assertContains(t, preview, mode)
	_, digestLine, _ := strings.Cut(preview, "SHA-256 digest ")
	digest, _, _ := strings.Cut(digestLine, "\n")
	assertContains(t, command("plan", "approve", "1", "--digest", digest), "Grant grant-1", mode)
	assertContains(t, command("receipt", "show", "grant-1"), "No calls recorded", mode)
	stop()
	assertContains(t, startup.String(), mode)
}

func startTestBroker(t *testing.T, dir string, out io.Writer, args ...string) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	var serveErr error
	socket := filepath.Join(dir, "ctl.sock")

	go func() {
		defer close(done)
		serveErr = runContext(ctx, append([]string{"--state", dir, "serve", "--repo", "acme/widget", "--pr", "42"}, args...), out)
	}()
	stop := func() {
		t.Helper()
		cancel()
		select {
		case <-done:
			if serveErr != nil {
				t.Errorf("serve: %v", serveErr)
			}
		case <-time.After(3 * time.Second):
			t.Error("broker did not stop after cancellation")
		}
	}
	t.Cleanup(stop)
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-tick.C:
			info, err := os.Lstat(socket)
			if err == nil && info.Mode()&os.ModeSocket != 0 && info.Mode().Perm() == 0600 {
				return func() {
					t.Helper()
					stop()
					if _, err := os.Lstat(socket); !errors.Is(err, os.ErrNotExist) {
						t.Errorf("socket remained after broker stopped: %v", err)
					}
				}
			}
		case <-done:
			t.Fatalf("broker stopped before listening: %v", serveErr)
		case <-deadline.C:
			t.Fatal("broker did not become ready")
		}
	}
}
