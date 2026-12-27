//go:build cgo && ((darwin && !ios) || (linux && !android))

package main

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestOfflineDockerPilot(t *testing.T) {
	image, socket := os.Getenv("AGENT_SECURITY_TEST_IMAGE"), os.Getenv("AGENT_SECURITY_TEST_SOCKET")
	if image == "" || socket == "" {
		t.Skip("set AGENT_SECURITY_TEST_IMAGE and AGENT_SECURITY_TEST_SOCKET to run the offline Docker pilot")
	}

	// Real workers reject any environment entry outside their allowlist before
	// speaking MCP. All three must pass isolation with this set on the host.
	const canary = "agent-security-offline-pilot-synthetic-token-7f3ad2"
	t.Setenv("GITHUB_TOKEN", canary)
	assertNoLeaks := func(t *testing.T, source, contents string) {
		t.Helper()
		lower := strings.ToLower(contents)
		for _, marker := range []struct {
			label string
			value string
		}{
			{"host credential canary", canary},
			{"fixture PR title", "offline review"},
			{"fixture check name", `"offline"`},
			{"fixture check payload", `"completed"`},
		} {
			// The CLI itself reports the terminal runtime state.
			if marker.label == "fixture check payload" {
				lower = strings.ReplaceAll(lower, "\nruntime \"completed\"\n", "\n")
			}
			if strings.Contains(lower, marker.value) {
				t.Errorf("%s exposed the %s", source, marker.label)
			}
		}
	}

	// Keep the broker's Unix socket path short, including on macOS.
	dir, err := os.MkdirTemp("/tmp", "asec-pilot-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	var startup bytes.Buffer
	t.Cleanup(func() {
		assertNoLeaks(t, "broker startup", startup.String())
		err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
			if err != nil || !entry.Type().IsRegular() {
				return err
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			assertNoLeaks(t, "persisted state", string(data))
			return nil
		})
		if err != nil {
			t.Error("could not scan all persisted state")
		}
	})
	startTestBroker(t, dir, &startup, "--runtime-image", image, "--docker-socket", socket)

	command := func(t *testing.T, ctx context.Context, args ...string) (string, error) {
		t.Helper()
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		var out bytes.Buffer
		err := runContext(ctx, append([]string{"--state", dir}, args...), &out)
		assertNoLeaks(t, "CLI output", out.String())
		if err != nil {
			assertNoLeaks(t, "CLI error", err.Error())
		}
		return out.String(), err
	}
	runOK := func(t *testing.T, ctx context.Context, args ...string) string {
		t.Helper()
		out, err := command(t, ctx, args...)
		if err != nil {
			t.Fatalf("%s %s failed", args[0], args[1])
		}
		return out
	}
	require := func(t *testing.T, output string, expected ...string) {
		t.Helper()
		for _, want := range expected {
			if !strings.Contains(output, want) {
				t.Errorf("expected CLI output to include %q", want)
			}
		}
	}

	const prRead = `Actor "pr-reader" | grant "GRANT-pr-reader" | action "github.pr.read" | decision "ok" ("allowed") | 1 attempt | shared usage 1`
	for _, tc := range []struct {
		name, cap              string
		runtime, checkDecision string
		roles, attempts        int
	}{
		{"three roles", "2", `Runtime "completed"`, `"ok" ("allowed") | 1 attempt | shared usage 2`, 3, 2},
		{"shared cap exhaustion", "1", `Runtime "failed" ("broker_denied")`, `"denied" ("budget_exhausted") | 0 attempts | shared usage 1`, 2, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer cancel()
			preview := runOK(t, ctx, "plan", "preview", "--repo", "acme/widget", "--pr", "42", "--duration", "5m", "--cap", tc.cap, "--checks")
			require(t, preview, "GitHub mode is offline fixture.")
			versionLine, _, _ := strings.Cut(preview, "\n")
			versionLine, _ = strings.CutPrefix(versionLine, "Plan version ")
			version, _, _ := strings.Cut(versionLine, " for acme/widget PR #42")
			if number, err := strconv.Atoi(version); err != nil || number <= 0 {
				t.Fatal("preview did not show a valid plan version")
			}
			_, digestLine, _ := strings.Cut(preview, "SHA-256 digest ")
			digest, _, _ := strings.Cut(digestLine, "\n")
			if !validDigest(digest) {
				t.Fatal("preview did not show a valid digest")
			}
			approval := []string{"plan", "approve", version, "--digest", digest}
			grant := "grant-" + version
			require(t, runOK(t, ctx, approval...), "Grant "+grant+" for acme/widget PR #42")
			if _, err := command(t, ctx, approval...); err == nil || !strings.Contains(err.Error(), "proposal is unknown, stale, expired, or already decided") {
				t.Fatal("replayed approval did not return the proposal denial")
			}

			require(t, runOK(t, ctx, "grant", "run", grant), `Runtime "running"`)
			tick := time.NewTicker(100 * time.Millisecond)
			defer tick.Stop()
			var receipt string
			for {
				receipt = runOK(t, ctx, "receipt", "show", grant)
				if !strings.Contains(receipt, `Runtime "running"`) {
					break
				}
				select {
				case <-ctx.Done():
					t.Fatal("worker run did not reach a terminal state")
				case <-tick.C:
				}
			}
			require(t, receipt, tc.runtime, `Verified role "coordinator"`, `Verified role "pr-reader"`,
				"Shared usage "+strconv.Itoa(tc.attempts)+" of "+tc.cap+" upstream requests",
				"Pinned head 0123456789abcdef0123456789abcdef01234567",
				strings.ReplaceAll(prRead, "GRANT", grant),
				`Actor "check-reader" | grant "`+grant+`-check-reader" | action "github.checks.list" | decision `+tc.checkDecision)
			if tc.roles == 3 {
				require(t, receipt, `Verified role "check-reader"`)
			}
			if strings.Count(receipt, "Verified role ") != tc.roles || strings.Count(receipt, "  Actor ") != 2 ||
				strings.Count(receipt, "    Page ") != tc.attempts ||
				strings.Count(receipt, `Page 1 | outcome "response"`) != tc.attempts {
				t.Error("receipt did not reconcile verified roles, calls, and charged attempts")
			}
			if _, err := command(t, ctx, "grant", "run", grant); err == nil || !strings.Contains(err.Error(), "grant has already been used for a runtime job") {
				t.Fatal("replayed grant run did not return the grant-use denial")
			}
		})
	}
}
