package worker

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/optimm/Purrmit/internal/mcp"
	"github.com/optimm/Purrmit/internal/plan"
)

func TestWorkerProtocol(t *testing.T) {
	for _, tt := range []struct {
		scope mcp.Scope
		want  []mcp.Call
	}{
		{
			scope: mcp.Scope{Role: plan.Coordinator, Children: []string{plan.PRReader, plan.CheckReader}},
			want:  []mcp.Call{{Name: "grants.delegate", Role: plan.PRReader}, {Name: "grants.delegate", Role: plan.CheckReader}},
		},
		{
			scope: mcp.Scope{Role: plan.PRReader, Action: plan.PRRead},
			want:  []mcp.Call{{Name: "actions.call", Action: plan.PRRead, Key: "runtime-" + plan.PRRead}},
		},
		{
			scope: mcp.Scope{Role: plan.CheckReader, Action: plan.ChecksList},
			want:  []mcp.Call{{Name: "actions.call", Action: plan.ChecksList, Key: "runtime-" + plan.ChecksList}},
		},
	} {
		t.Run(tt.scope.Role, func(t *testing.T) {
			testWorkerExchange(t, tt.scope, tt.want, "", func(in io.Reader, out io.Writer) error {
				return runProtocol(tt.scope.Role, in, out)
			})
		})
	}
}

func TestWorkerStopsOnNonOKToolResult(t *testing.T) {
	scope := mcp.Scope{Role: plan.Coordinator, Children: []string{plan.PRReader, plan.CheckReader}}
	for _, decision := range []string{"denied", "needs_approval", "in_progress", "unknown"} {
		t.Run(decision, func(t *testing.T) {
			testWorkerExchange(t, scope, nil, decision, func(in io.Reader, out io.Writer) error {
				return runProtocol(scope.Role, in, out)
			})
		})
	}
}

// The host leaves its response pipe open until cleanup. The worker must end
// its side of the session when the script finishes, even without host EOF.
func testWorkerExchange(t *testing.T, scope mcp.Scope, want []mcp.Call, decision string, worker func(io.Reader, io.Writer) error) {
	t.Helper()
	hostIn, workerOut := io.Pipe()
	workerIn, hostOut := io.Pipe()
	t.Cleanup(func() {
		hostIn.Close()
		workerOut.Close()
		workerIn.Close()
		hostOut.Close()
	})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	workerDone := make(chan error, 1)
	hostDone := make(chan error, 1)
	var calls []mcp.Call
	go func() {
		hostDone <- mcp.Serve(ctx, hostIn, hostOut, scope, func(call mcp.Call) mcp.Result {
			calls = append(calls, call)
			switch call.Name {
			case "actions.discover":
				return mcp.Result{Decision: "ok", Data: scope}
			case "plans.preview":
				if decision != "" {
					return mcp.Result{Decision: decision, Reason: "fixture-marker"}
				}
				return mcp.Result{Decision: "ok", Data: planView{
					Role: scope.Role, Repo: "acme/widget", PR: 42, Cap: 4, Deadline: time.Now().Add(time.Minute),
				}}
			case "grants.delegate":
				return mcp.Result{Decision: "ok", Data: map[string]string{"role": call.Role}}
			case "actions.call":
				if call.Action == plan.PRRead {
					return mcp.Result{Decision: "ok", Data: map[string]any{"pr": map[string]string{"title": "offline"}}}
				}
				return mcp.Result{Decision: "ok", Data: map[string]any{"checks": []any{}}}
			default:
				return mcp.Result{Decision: "denied"}
			}
		})
	}()
	go func() {
		err := worker(workerIn, workerOut)
		workerOut.Close()
		workerDone <- err
	}()
	select {
	case err := <-workerDone:
		var expected error
		if decision != "" {
			expected = errDecision
		}
		if err != expected {
			t.Fatalf("worker error = %v, want %v", err, expected)
		}
	case <-ctx.Done():
		t.Fatal("worker did not exit before host EOF")
	}
	select {
	case err := <-hostDone:
		var expected error
		if decision != "" {
			expected = mcp.ErrDenied
		}
		if err != expected {
			t.Fatalf("host error = %v, want %v", err, expected)
		}
	case <-ctx.Done():
		t.Fatal("host did not exit on worker EOF")
	}
	want = append([]mcp.Call{{Name: "actions.discover"}, {Name: "plans.preview"}}, want...)
	if !slices.Equal(calls, want) {
		t.Fatalf("calls = %+v, want %+v", calls, want)
	}
}

func TestWorkerRejectsInvalidMCPResponse(t *testing.T) {
	for _, first := range []string{
		"",
		`{"jsonrpc":"2.0","id":1,"result":{}}`,
		`{"jsonrpc":"2.0","id":2,"result":{"protocolVersion":"2025-11-25","serverInfo":{"name":"offline","version":"1"},"capabilities":{"tools":{}}}}` + "\n",
		`{"jsonrpc":"2.0","id":1,"error":{"code":-32603,"message":"fixture-marker"}}` + "\n",
		strings.Repeat("x", mcp.MaxResponseBytes) + "\n",
	} {
		var out bytes.Buffer
		if err := runProtocol(plan.PRReader, strings.NewReader(first), &out); err != errResponse {
			t.Fatalf("worker error = %v, want %v", err, errResponse)
		}
		requests := strings.Split(strings.TrimSpace(out.String()), "\n")
		if len(requests) != 1 || !strings.Contains(requests[0], `"method":"initialize"`) {
			t.Fatalf("requests = %q, want only initialize", requests)
		}
	}
}

func TestMCPFrameBounds(t *testing.T) {
	for _, limit := range []int{mcp.MaxRequestBytes, mcp.MaxResponseBytes} {
		valid := strings.Repeat("x", limit-1) + "\n"
		frame, err := readFrame(bufio.NewReaderSize(strings.NewReader(valid), limit), limit)
		if err != nil || string(frame) != valid {
			t.Fatalf("reading frame of %d bytes: %v", limit, err)
		}
		input := strings.NewReader("x" + valid)
		if _, err := readFrame(bufio.NewReaderSize(input, limit), limit); err == nil || input.Len() != 1 {
			t.Fatalf("oversized frame: remaining bytes = %d, error = %v", input.Len(), err)
		}
	}
}

func TestWorkerRejectsInvalidRoleWithoutWriting(t *testing.T) {
	var out bytes.Buffer
	if err := Run("admin", strings.NewReader(""), &out); err == nil || out.Len() != 0 {
		t.Fatalf("output = %q, error = %v", out.String(), err)
	}
}

func TestVerifyEnvironment(t *testing.T) {
	defaults := []string{
		"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
		"HOSTNAME=123456789abc",
		"HOME=/",
	}
	if err := verifyEnvironment(defaults); err != nil {
		t.Fatal(err)
	}
	for _, entry := range []string{
		"GITHUB_TOKEN=secret-marker",
		"DOCKER_HOST=unix:///run/docker.sock",
		"SSH_AUTH_SOCK=/tmp/socket",
		"PATH=/tmp/bin",
		"HOSTNAME=abcd1234ABCZ",
		"HOME=/tmp/user",
	} {
		err := verifyEnvironment([]string{entry})
		if err == nil || strings.Contains(err.Error(), entry) || strings.Contains(err.Error(), "secret-marker") {
			t.Errorf("expected a generic rejection of an unexpected environment entry, got %v", err)
		}
	}
}
