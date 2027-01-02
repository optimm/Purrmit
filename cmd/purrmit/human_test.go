package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/optimm/Purrmit/internal/broker"
	"github.com/optimm/Purrmit/internal/control"
	"github.com/optimm/Purrmit/internal/launcher"
	"github.com/optimm/Purrmit/internal/ledger"
	"github.com/optimm/Purrmit/internal/plan"
)

func TestParseHuman(t *testing.T) {
	digest := strings.Repeat("ab", 32)
	tests := []struct {
		name    string
		args    []string
		state   string
		request control.Request
		runtime launcher.Docker
	}{
		{
			name:    "serve with runtime",
			args:    []string{"serve", "--repo", "acme/widget", "--pr", "42", "--runtime-image", "sha256:" + digest, "--docker-socket", "/tmp/docker.sock"},
			request: control.Request{Op: serveOp, Repo: "acme/widget", PR: 42},
			runtime: launcher.Docker{Image: "sha256:" + digest, Socket: "/tmp/docker.sock"},
		},
		{
			name:    "serve",
			args:    []string{"--state", "/tmp/widget 42", "serve", "--repo", "acme/widget", "--pr", "042"},
			state:   "/tmp/widget 42",
			request: control.Request{Op: serveOp, Repo: "acme/widget", PR: 42},
		},
		{
			name:    "preview",
			args:    []string{"plan", "preview", "--repo", "acme/widget", "--pr", "42", "--duration", "5m", "--cap", "4", "--checks"},
			request: control.Request{Op: control.OpPreview, Repo: "acme/widget", PR: 42, Duration: 5 * time.Minute, Cap: 4, Checks: true},
		},
		{
			name:    "preview without checks",
			args:    []string{"plan", "preview", "--repo", "acme/widget", "--pr", "42", "--duration", "5m", "--cap", "4"},
			request: control.Request{Op: control.OpPreview, Repo: "acme/widget", PR: 42, Duration: 5 * time.Minute, Cap: 4},
		},
		{
			name:    "human-only preview",
			args:    []string{"plan", "preview", "--repo", "acme/widget", "--pr", "42", "--duration", "5m", "--cap", "4", "--human-only"},
			request: control.Request{Op: control.OpPreview, Repo: "acme/widget", PR: 42, Duration: 5 * time.Minute, Cap: 4, HumanOnly: true},
		},
		{
			name:    "approve",
			args:    []string{"plan", "approve", "1", "--digest", digest},
			request: control.Request{Op: control.OpApprove, Version: 1, Digest: digest},
		},
		{
			name:    "reject",
			args:    []string{"plan", "reject", "2", "--digest", digest},
			request: control.Request{Op: control.OpReject, Version: 2, Digest: digest},
		},
		{
			name:    "run",
			args:    []string{"grant", "run", "grant-1"},
			request: control.Request{Op: control.OpRun, GrantID: "grant-1"},
		},
		{
			name:    "read",
			args:    []string{"grant", "read", "grant-1"},
			request: control.Request{Op: control.OpRead, GrantID: "grant-1"},
		},
		{
			name:    "revoke",
			args:    []string{"grant", "revoke", "grant-1"},
			request: control.Request{Op: control.OpRevoke, GrantID: "grant-1"},
		},
		{
			name:    "receipt",
			args:    []string{"receipt", "show", "grant-1"},
			request: control.Request{Op: control.OpReceipt, GrantID: "grant-1"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			command, err := parseHuman(tt.args)
			if err != nil || command.state != tt.state || command.request != tt.request || command.runtime.Image != tt.runtime.Image || command.runtime.Socket != tt.runtime.Socket {
				t.Fatalf("parseHuman(%q) = %+v, %v; want %+v", tt.args, command, err, humanCommand{state: tt.state, request: tt.request, runtime: tt.runtime})
			}
		})
	}
}

func TestRunRejectsInvalidHumanOptions(t *testing.T) {
	imageID := "sha256:" + strings.Repeat("ab", 32)
	for _, args := range [][]string{
		{"--state"},
		{"--state", ""},
		{"--state", "--help"},
		{"--state", "/tmp/state"},
		{"--state", "/tmp/state", "demo"},
		{"serve", "--repo", "acme/widget"},
		{"serve", "--repo", "acme/widget", "--pr", "0"},
		{"serve", "--repo", "acme/widget", "--pr", "42", "--checks"},
		{"serve", "--repo", "acme/widget", "--pr", "42", "--human-only"},
		{"serve", "--repo", "acme/widget", "--pr", "42", "--runtime-image", imageID},
		{"serve", "--repo", "acme/widget", "--pr", "42", "--docker-socket", "/tmp/docker.sock"},
		{"serve", "--repo", "acme/widget", "--pr", "42", "--runtime-image=", "--docker-socket="},
		{"serve", "--repo", "acme/widget", "--pr", "42", "--runtime-image", "agent-security:latest", "--docker-socket", "/tmp/docker.sock"},
		{"serve", "--repo", "acme/widget", "--pr", "42", "--runtime-image", imageID, "--docker-socket", "docker.sock"},
		{"serve", "--repo", "acme/widget", "--pr", "42", "--github-app-id", "1", "--github-installation-id", "2", "--github-repository-id", "3"},
		{"plan"},
		{"plan", "preview", "--repo", "acme/widget", "--pr", "42", "--duration", "five", "--cap", "4"},
		{"plan", "preview", "--repo", "acme/widget", "--pr", "42", "--duration", "5m"},
		{"plan", "preview", "--repo", "acme/widget", "--pr", "42", "--duration", "5m", "--cap", "4", "extra"},
		{"plan", "approve", "1"},
		{"plan", "approve", "1", "--digest", strings.Repeat("AB", 32)},
		{"plan", "approve", "1", "--digest", strings.Repeat("zz", 32)},
		{"plan", "reject", "0", "--digest", strings.Repeat("ab", 32)},
		{"grant", "revoke", ""},
		{"grant", "run", "grant-1", "--role", "coordinator"},
		{"grant", "read", "grant-1", "--checks"},
		{"grant", "read"},
		{"receipt", "show", "--all"},
	} {
		t.Run(strings.Join(args, "_"), func(t *testing.T) {
			var out bytes.Buffer
			if _, err := parseHuman(args); err == nil {
				t.Fatalf("parseHuman(%q) succeeded", args)
			}
			if err := run(args, &out); err == nil || out.Len() != 0 {
				t.Fatalf("run(%q) error = %v and output = %q", args, err, out.String())
			}
		})
	}
}

func TestServeRejectsInvalidGitHubAppIDs(t *testing.T) {
	base := []string{"serve", "--repo", "acme/widget", "--pr", "42", "--runtime-image", "sha256:" + strings.Repeat("ab", 32), "--docker-socket", "/tmp/docker.sock"}
	for _, args := range [][]string{
		{"--github-app-id=1"},
		{"--github-app-id=1", "--github-installation-id=2", "--github-repository-id="},
		{"--github-app-id=0", "--github-installation-id=2", "--github-repository-id=3"},
		{"--github-app-id=1", "--github-installation-id=-2", "--github-repository-id=3"},
		{"--github-app-id=1", "--github-installation-id=2", "--github-repository-id=+3"},
		{"--github-app-id=1", "--github-installation-id=2", "--github-repository-id=0x3"},
		{"--github-app-id=1", "--github-installation-id=2", "--github-repository-id=9223372036854775808"},
	} {
		if _, err := parseHuman(append(base, args...)); err == nil {
			t.Errorf("serve accepted invalid GitHub App options %q", args)
		}
	}
}

func TestPrintRunStatus(t *testing.T) {
	response := control.Response{
		Receipt: &ledger.Receipt{RootGrantID: "grant-1"},
		Run: &control.RunStatus{
			State:  "failed",
			Roles:  []string{plan.Coordinator, plan.PRReader},
			Reason: "worker unavailable",
		},
	}
	for _, op := range []string{control.OpRun, control.OpReceipt, control.OpRevoke} {
		var out bytes.Buffer
		if err := printResponse(&out, "", control.Request{Op: op}, response); err != nil {
			t.Fatal(err)
		}
		assertContains(t, out.String(), `Runtime "failed" ("worker unavailable")`, `Verified role "coordinator"`, `Verified role "pr-reader"`)
	}
	response.Run = nil
	var out bytes.Buffer
	if err := printResponse(&out, "", control.Request{Op: control.OpRun}, response); err == nil || out.Len() != 0 {
		t.Fatalf("run without status error = %v, output = %q", err, out.String())
	}
}

func TestPrintPreview(t *testing.T) {
	deadline := time.Date(2026, 12, 27, 9, 5, 0, 123, time.FixedZone("UTC+1", 3600))
	digest := strings.Repeat("ab", 32)
	preview := &plan.Preview{
		Version: 3,
		Digest:  digest,
		Diff:    []string{"+ role check-reader", "~ shared request cap 2 -> 4"},
		Plan: plan.Plan{
			Creator: "uid-501", Resource: plan.Resource{Repo: "acme/widget", PR: 42},
			Duration: 5 * time.Minute, Deadline: deadline, Cap: 4,
			Roles: []plan.Role{
				{ID: plan.Coordinator, Delegate: []string{plan.PRRead, plan.ChecksList}},
				{ID: plan.CheckReader, Parent: plan.Coordinator, Perform: []string{plan.ChecksList}},
			},
			Actions: []plan.Action{{Name: plan.ChecksList, Version: "v1", Fields: []string{"name", "status"}}},
		},
	}
	var out bytes.Buffer
	if err := printResponse(&out, "/tmp/user's widget $HOME", control.Request{Op: control.OpPreview}, control.Response{Preview: preview}); err != nil {
		t.Fatal(err)
	}
	assertContains(t, out.String(),
		"Plan version 3 for acme/widget PR #42", "Requested by uid-501",
		"Deadline 2026-12-27T08:05:00.000000123Z (5m0s from preview)", "Shared request cap 4 upstream requests",
		"SHA-256 digest "+digest, "+ role check-reader", "~ shared request cap 2 -> 4",
		"coordinator | perform none | delegate github.pr.read, github.checks.list",
		"check-reader (parent coordinator) | perform github.checks.list | delegate none",
		"github.checks.list (v1) | name, status",
		`purrmit --state '/tmp/user'\''s widget $HOME' plan approve 3 --digest `+digest,
		`purrmit --state '/tmp/user'\''s widget $HOME' plan reject 3 --digest `+digest,
	)
}

func TestPrintRuntimePendingApproval(t *testing.T) {
	digest := strings.Repeat("ab", 32)
	response := control.Response{
		Receipt: &ledger.Receipt{RootGrantID: "grant-1"},
		Run: &control.RunStatus{
			State: "needs_approval",
			Roles: []string{plan.Coordinator},
			Preview: &plan.Preview{
				Version: 2,
				Digest:  digest,
				Diff:    []string{"+ role check-reader"},
				Plan:    plan.Plan{Resource: plan.Resource{Repo: "acme/widget", PR: 42}},
			},
		},
	}
	var out bytes.Buffer
	request := control.Request{Op: control.OpReceipt}
	if err := printResponse(&out, "/tmp/runtime state", request, response); err != nil {
		t.Fatal(err)
	}
	assertContains(t, out.String(),
		`Runtime "needs_approval"`, "Plan version 2 for acme/widget PR #42",
		"+ role check-reader", "SHA-256 digest "+digest,
		`purrmit --state '/tmp/runtime state' plan approve 2 --digest `+digest,
		`purrmit --state '/tmp/runtime state' plan reject 2 --digest `+digest,
	)
	out.Reset()
	response.Run.Preview = nil
	if err := printResponse(&out, "", request, response); err == nil || out.Len() != 0 {
		t.Fatalf("pending approval without preview error = %v, output = %q", err, out.String())
	}
}

func TestPrintReceipt(t *testing.T) {
	now := time.Date(2026, 12, 27, 8, 0, 0, 0, time.UTC)
	pin := strings.Repeat("ab", 20)
	receipt := &ledger.Receipt{
		Version: 3, Digest: strings.Repeat("ab", 32), RootGrantID: "grant-3", Baseline: plan.VersionRef{Version: 1},
		Resource: plan.Resource{Repo: "acme/widget", PR: 42}, Approver: "uid-501", ApprovedAt: now,
		Pin: pin, Used: 2, Cap: 4, ExpiresAt: now.Add(5 * time.Minute), EndTime: now.Add(time.Minute), EndReason: "revoked",
		Calls: []ledger.CallReceipt{{
			ActorID: plan.CheckReader, GrantID: "grant-3/check-reader", Action: plan.ChecksList, Decision: "denied", Reason: "revoked",
			Used: 2, Suppressed: true, Attempts: []ledger.Attempt{
				{Page: 1, Outcome: "succeeded", ReservedAt: now, FinishedAt: now.Add(time.Second)},
				{Page: 2, Outcome: "reserved", ReservedAt: now.Add(2 * time.Second)},
			},
		}, {
			ActorID: plan.PRReader, GrantID: "grant-3/pr-reader", Action: plan.PRRead, Decision: "ok", Used: 1,
			Attempts: []ledger.Attempt{{Page: 1, Outcome: "succeeded", ReservedAt: now, FinishedAt: now.Add(time.Second)}},
		}},
	}
	for _, op := range []string{control.OpApprove, control.OpRevoke, control.OpReceipt} {
		t.Run(op, func(t *testing.T) {
			var out bytes.Buffer
			if err := printResponse(&out, "", control.Request{Op: op}, control.Response{Receipt: receipt}); err != nil {
				t.Fatal(err)
			}
			assertContains(t, out.String(),
				"Grant grant-3 for acme/widget PR #42", "Approved by uid-501 at 2026-12-27T08:00:00Z",
				"Reviewed against approved plan version 1", "Pinned head "+pin,
				"Status revoked | effective end 2026-12-27T08:01:00Z | deadline 2026-12-27T08:05:00Z",
				"Shared usage 2 of 4 upstream requests", `Actor "check-reader"`, `decision "denied" ("revoked") | result suppressed | 2 attempts`,
				`Page 1 | outcome "succeeded" | reserved 2026-12-27T08:00:00Z | finished 2026-12-27T08:00:01Z`,
				`Page 2 | outcome "reserved" | reserved 2026-12-27T08:00:02Z`+"\n",
				`Actor "pr-reader" | grant "grant-3/pr-reader" | action "github.pr.read" | decision "ok" | 1 attempt | shared usage 1`,
			)
		})
	}
}

func TestPrintRead(t *testing.T) {
	title := "title\n\x1b[2J"
	name, status := "check\nname", "queued\r"
	draft := false
	request := control.Request{Op: control.OpRead, GrantID: "grant-1"}
	response := control.Response{
		Receipt: &ledger.Receipt{RootGrantID: "grant-1"},
		Read: &control.HumanRead{
			PR:     &broker.PR{Title: &title, Draft: &draft},
			Checks: []broker.Check{{Name: &name, Status: &status}},
		},
	}
	var out bytes.Buffer
	if err := printResponse(&out, "", request, response); err != nil {
		t.Fatal(err)
	}
	assertContains(t, out.String(), "Grant grant-1", "Human-only read", `PR title "title\n\x1b[2J"`, "PR draft false", `name "check\nname" | status "queued\r"`)
	for _, raw := range []string{title, name, status, "PR head"} {
		if strings.Contains(out.String(), raw) {
			t.Errorf("unexpected output for %q: %q", raw, out.String())
		}
	}
	out.Reset()
	response.Read = nil
	if err := printResponse(&out, "", request, response); err == nil || strings.Contains(out.String(), "Human-only read") {
		t.Fatalf("nil read error = %v, output = %q", err, out.String())
	}
	assertContains(t, out.String(), "Grant grant-1")
}

func TestPrintResponseErrors(t *testing.T) {
	for _, op := range []string{control.OpPreview, control.OpApprove, control.OpRead, control.OpRevoke, control.OpReceipt, control.OpReject, "invalid"} {
		var out bytes.Buffer
		if err := printResponse(&out, "", control.Request{Op: op, Version: 3}, control.Response{}); err == nil || out.Len() != 0 {
			t.Errorf("printResponse(%q) error = %v, output = %q", op, err, out.String())
		}
	}
	request := control.Request{Op: control.OpReject, Version: 3}
	response := control.Response{Rejected: 3}
	var out bytes.Buffer
	if err := printResponse(&out, "", request, response); err != nil || out.String() != "Rejected plan version 3\n" {
		t.Fatalf("reject output = %q, error = %v", out.String(), err)
	}
	writeErr := errors.New("output unavailable")
	if err := printResponse(failingWriter{writeErr}, "", request, response); !errors.Is(err, writeErr) {
		t.Errorf("printResponse error = %v, want %v", err, writeErr)
	}
}

func assertContains(t *testing.T, output string, expected ...string) {
	t.Helper()
	for _, want := range expected {
		if !strings.Contains(output, want) {
			t.Errorf("expected %q in output:\n%s", want, output)
		}
	}
}

type failingWriter struct{ err error }

func (w failingWriter) Write([]byte) (int, error) { return 0, w.err }
