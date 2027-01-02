//go:build cgo && unix

package control

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/optimm/Purrmit/internal/github"
	"github.com/optimm/Purrmit/internal/mcp"
	"github.com/optimm/Purrmit/internal/plan"
)

type runnerFunc func(context.Context, string, func(io.Reader, io.Writer) error) error

func (f runnerFunc) Run(ctx context.Context, role string, handle func(io.Reader, io.Writer) error) error {
	return f(ctx, role, handle)
}

func attachWorker(ctx context.Context, handle, worker func(io.Reader, io.Writer) error) error {
	hostIn, workerOut := io.Pipe()
	workerIn, hostOut := io.Pipe()
	closeHost := func() {
		hostIn.Close()
		hostOut.Close()
	}
	stop := context.AfterFunc(ctx, closeHost)
	defer stop()
	workerDone := make(chan error, 1)
	go func() {
		err := worker(workerIn, workerOut)
		workerOut.Close()
		workerIn.Close()
		workerDone <- err
	}()
	hostErr := handle(hostIn, hostOut)
	closeHost()
	return errors.Join(hostErr, <-workerDone)
}

const initialized = `{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n"

var initialize = fmt.Sprintf(`{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":%q,"capabilities":{},"clientInfo":{"name":"test-worker","version":"1"}}}`, mcp.ProtocolVersion) + "\n"

type workerCall struct {
	tool    string
	args    string
	want    string
	inspect func(mcp.Result)
}

func (call workerCall) frame(id int) string {
	return fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":%q,"arguments":%s}}`+"\n",
		id, call.tool, call.args)
}

func delegation(role string) workerCall {
	return workerCall{tool: "grants.delegate", args: fmt.Sprintf(`{"role":%q}`, role)}
}

func readAction(action string) workerCall {
	return workerCall{tool: "actions.call", args: fmt.Sprintf(`{"action":%q,"key":%q}`, action, "runtime-"+action)}
}

func workerCalls(role string, checks bool) []workerCall {
	switch role {
	case plan.Coordinator:
		calls := []workerCall{delegation(plan.PRReader)}
		if checks {
			calls = append(calls, delegation(plan.CheckReader))
		}
		return calls
	case plan.PRReader:
		return []workerCall{readAction(plan.PRRead)}
	case plan.CheckReader:
		return []workerCall{readAction(plan.ChecksList)}
	}
	return nil
}

func script(calls []workerCall, extra string, afterInitialize func() error) func(io.Reader, io.Writer) error {
	return func(input io.Reader, output io.Writer) error {
		decoder := json.NewDecoder(input)
		if _, err := io.WriteString(output, initialize); err != nil {
			return err
		}
		var init struct {
			Result struct {
				ProtocolVersion string
			}
		}
		if err := decoder.Decode(&init); err != nil || init.Result.ProtocolVersion != mcp.ProtocolVersion {
			return fmt.Errorf("invalid initialize response: %v", err)
		}
		if _, err := io.WriteString(output, initialized); err != nil {
			return err
		}
		if afterInitialize != nil {
			if err := afterInitialize(); err != nil {
				return err
			}
		}
		for i, call := range calls {
			if _, err := io.WriteString(output, call.frame(i+1)); err != nil {
				return err
			}
			var reply struct {
				ID     int
				Error  json.RawMessage
				Result struct {
					StructuredContent mcp.Result
				}
			}
			if err := decoder.Decode(&reply); err != nil {
				return err
			}
			want := call.want
			if want == "" {
				want = "ok"
			}
			got := reply.Result.StructuredContent.Decision
			if len(reply.Error) != 0 {
				got = "rpc_error"
			}
			if reply.ID != i+1 || got != want {
				return fmt.Errorf("call %d to %s returned %s, want %s", i+1, call.tool, got, want)
			}
			if call.inspect != nil {
				call.inspect(reply.Result.StructuredContent)
			}
		}
		if extra != "" {
			_, err := io.WriteString(output, extra)
			return err
		}
		return nil
	}
}

func enableRunner(t *testing.T, s *Service, runner Runner) context.CancelFunc {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	if err := s.EnableRuntime(ctx, runner); err != nil {
		t.Fatal(err)
	}
	return cancel
}

func approveGrant(t *testing.T, s *Service, checks bool) string {
	t.Helper()
	p := send(t, s, previewReq(checks)).Preview
	return send(t, s, decisionReq(OpApprove, p)).Receipt.RootGrantID
}

func awaitSignal(t *testing.T, signal <-chan struct{}) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for runtime")
	}
}

func waitRuntime(t *testing.T, s *Service) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		s.Wait()
		close(done)
	}()
	awaitSignal(t, done)
}

type adapterFunc func(github.Request) (github.Response, error)

func (f adapterFunc) Do(req github.Request) (github.Response, error) { return f(req) }

func TestLiveRuntimeAdapterFailureAndRevocation(t *testing.T) {
	app := github.AppConfig{AppID: 1, InstallationID: 2, RepositoryID: 3}
	s, err := NewWithGitHubApp(t.TempDir(), human, resource, clockTime, app)
	if err != nil {
		t.Fatal(err)
	}
	grant := approveGrant(t, s, false)
	run := Request{Op: OpRun, GrantID: grant}
	var launches atomic.Int32
	enableRunner(t, s, runnerFunc(func(ctx context.Context, role string, handle func(io.Reader, io.Writer) error) error {
		launches.Add(1)
		return attachWorker(ctx, handle, script(workerCalls(role, false), "", nil))
	}))
	s.newApp = func(context.Context, github.AppConfig, plan.Resource, bool) (github.Adapter, error) {
		return nil, errors.New("sensitive adapter failure")
	}
	denied(t, s, run, errRuntime)
	before := send(t, s, Request{Op: OpReceipt, GrantID: grant})
	if launches.Load() != 0 || before.Receipt.RuntimeUsed || before.Receipt.Used != 0 {
		t.Fatalf("adapter setup failure launched a workload or used the grant: %+v", before.Receipt)
	}

	entered, cancelled := make(chan struct{}), make(chan struct{})
	s.newApp = func(ctx context.Context, cfg github.AppConfig, bound plan.Resource, checks bool) (github.Adapter, error) {
		deadline, hasDeadline := ctx.Deadline()
		if cfg != app || bound != resource || checks || !hasDeadline || time.Until(deadline) > maxRuntime {
			t.Fatalf("adapter did not bind to the approved configuration: %+v %+v %t %v", cfg, bound, checks, deadline)
		}
		return adapterFunc(func(req github.Request) (github.Response, error) {
			if req.Action != plan.PRRead || req.Resource != resource || req.Page != 1 {
				return github.Response{}, errors.New("unexpected request scope")
			}
			close(entered)
			<-ctx.Done()
			close(cancelled)
			return github.Response{}, ctx.Err()
		}), nil
	}
	send(t, s, run)
	awaitSignal(t, entered)
	send(t, s, Request{Op: OpRevoke, GrantID: grant})
	awaitSignal(t, cancelled)
	waitRuntime(t, s)
	after := send(t, s, Request{Op: OpReceipt, GrantID: grant})
	if after.Run.State != "failed" || after.Run.Reason != "revoked" || after.Receipt.Used != 1 || after.Receipt.Pin != "" {
		t.Fatalf("revocation did not stop and account for the live job: %+v, %+v", after.Run, after.Receipt)
	}
}

func TestRuntimeAccountingAndSingleUseAcrossRestart(t *testing.T) {
	for _, checks := range []bool{false, true} {
		name := "PR only"
		if checks {
			name = "PR and checks"
		}
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			s := openService(t, dir, clockTime)
			grant := approveGrant(t, s, checks)
			run := Request{Op: OpRun, GrantID: grant}
			show := Request{Op: OpReceipt, GrantID: grant}
			denied(t, s, run, errRuntime)

			var launched []string
			runner := runnerFunc(func(ctx context.Context, role string, handle func(io.Reader, io.Writer) error) error {
				launched = append(launched, role)
				deadline, hasDeadline := ctx.Deadline()
				if !hasDeadline || time.Until(deadline) > maxRuntime {
					return errors.New("runtime has no bounded deadline")
				}
				return attachWorker(ctx, handle, script(workerCalls(role, checks), "", nil))
			})
			enableRunner(t, s, runner)
			denied(t, s, Request{Op: OpRun, GrantID: grant, Repo: resource.Repo}, errInvalidRequest)
			denied(t, s, Request{Op: OpRun, GrantID: "grant-99"}, errGrant)
			started := send(t, s, run)
			if started.Run.State != "running" || started.Receipt.Used != 0 || len(started.Run.Roles) != 0 {
				t.Fatalf("unexpected start response: %+v, %+v", started.Run, started.Receipt)
			}
			waitRuntime(t, s)
			wantRoles := []string{plan.Coordinator, plan.PRReader}
			wantActions := []string{plan.PRRead}
			if checks {
				wantRoles = append(wantRoles, plan.CheckReader)
				wantActions = append(wantActions, plan.ChecksList)
			}
			result := send(t, s, show)
			if result.Run.State != "completed" || result.Run.Reason != "" ||
				!slices.Equal(result.Run.Roles, wantRoles) || !slices.Equal(launched, wantRoles) {
				t.Fatalf("unexpected run status or launches: %+v, %v", result.Run, launched)
			}
			receipt := result.Receipt
			if receipt.Pin != offlineHead || receipt.Used != len(wantActions) || len(receipt.Calls) != len(wantActions) {
				t.Fatalf("unexpected receipt: %+v", receipt)
			}
			for i, call := range receipt.Calls {
				if call.ActorID != wantRoles[i+1] || call.GrantID != grant+"-"+wantRoles[i+1] ||
					call.Resource != resource || call.Action != wantActions[i] || call.Decision != "ok" ||
					call.Pin != offlineHead || call.Used != i+1 || len(call.Attempts) != 1 {
					t.Fatalf("unexpected scoped call: %+v", call)
				}
			}
			result.Run.Roles[0] = "modified"
			if next := send(t, s, show).Run; !slices.Equal(next.Roles, wantRoles) {
				t.Fatalf("receipt exposed mutable run status: %+v", next)
			}
			denied(t, s, run, errRuntimeUsed)

			s = openService(t, dir, clockTime)
			enableRunner(t, s, runner)
			denied(t, s, run, errRuntimeUsed)
			restarted := send(t, s, show)
			if restarted.Run.State != "used" || restarted.Receipt.Used != receipt.Used ||
				len(restarted.Receipt.Calls) != len(receipt.Calls) {
				t.Fatalf("restarted receipt lost runtime use: %+v, %+v", restarted.Run, restarted.Receipt)
			}
		})
	}
}

func TestRuntimeRejectsBadAttachedStreams(t *testing.T) {
	tests := []struct {
		name       string
		role       string
		calls      []workerCall
		extra      string
		attach     string
		wantUsed   int
		wantReason string
	}{
		{name: "coordinator spoof", role: plan.Coordinator, calls: []workerCall{
			{tool: "grants.delegate", args: `{"role":"pr-reader","actor_id":"uid-501","grant_id":"grant-1"}`, want: "rpc_error"},
		}, wantReason: "invalid_worker_protocol"},
		{name: "sibling client name", role: plan.PRReader, attach: "sibling-name", wantReason: "broker_denied"},
		{name: "human operation", role: plan.PRReader, calls: []workerCall{
			{tool: "grants.revoke", args: `{"grant_id":"grant-1"}`, want: "rpc_error"},
		}, wantReason: "invalid_worker_protocol"},
		{name: "repository spoof", role: plan.PRReader, calls: []workerCall{
			{tool: "actions.call", args: `{"action":"github.pr.read","key":"other","repo":"outside/scope"}`, want: "rpc_error"},
		}, wantReason: "invalid_worker_protocol"},
		{name: "PR spoof", role: plan.PRReader, calls: []workerCall{
			{tool: "actions.call", args: `{"action":"github.pr.read","key":"other","pr":999}`, want: "rpc_error"},
		}, wantReason: "invalid_worker_protocol"},
		{name: "unapproved child", role: plan.Coordinator, calls: []workerCall{
			{tool: "grants.delegate", args: `{"role":"uid-501"}`, want: "denied"},
		}, wantReason: "broker_denied"},
		{name: "duplicate delegation", role: plan.Coordinator, calls: []workerCall{
			delegation(plan.PRReader), {tool: "grants.delegate", args: `{"role":"pr-reader"}`, want: "denied"},
		}, wantReason: "broker_denied"},
		{name: "incomplete delegation", role: plan.Coordinator, calls: []workerCall{delegation(plan.PRReader)}, wantReason: "invalid_worker_protocol"},
		{name: "missing read", role: plan.PRReader, calls: []workerCall{}, wantReason: "invalid_worker_protocol"},
		{name: "extra command", role: plan.PRReader, extra: "{}\n", wantUsed: 1, wantReason: "invalid_worker_protocol"},
		{name: "pipelined reads", role: plan.PRReader, attach: "pipeline", wantUsed: 1, wantReason: "broker_denied"},
		{name: "oversized command", role: plan.PRReader, calls: []workerCall{}, extra: strings.Repeat("a", mcp.MaxRequestBytes) + "\n", wantReason: "invalid_worker_protocol"},
		{name: "nil attachment", role: plan.Coordinator, attach: "nil", wantReason: "invalid_worker_protocol"},
		{name: "double attachment", role: plan.PRReader, attach: "double", wantUsed: 1, wantReason: "invalid_worker_protocol"},
		{name: "no attachment", role: plan.Coordinator, attach: "none", wantReason: "launcher_failed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := openService(t, t.TempDir(), clockTime)
			grant := approveGrant(t, s, true)
			enableRunner(t, s, runnerFunc(func(ctx context.Context, role string, handle func(io.Reader, io.Writer) error) error {
				if role != tt.role {
					return attachWorker(ctx, handle, script(workerCalls(role, true), "", nil))
				}
				switch tt.attach {
				case "nil":
					return handle(nil, nil)
				case "none":
					return nil
				case "sibling-name":
					init := strings.Replace(initialize, "test-worker", plan.CheckReader, 1)
					discover := workerCall{tool: "actions.discover", args: "{}"}
					input := init + initialized + discover.frame(1) + readAction(plan.ChecksList).frame(2)
					var output bytes.Buffer
					err := handle(strings.NewReader(input), &output)
					if !strings.Contains(output.String(), `"data":{"role":"pr-reader","action":"github.pr.read","children":[]}`) ||
						!strings.Contains(output.String(), `"decision":"denied","reason":"out_of_scope"`) {
						t.Errorf("spoofed client name did not preserve the attachment's scope: %s", &output)
					}
					return err
				case "pipeline":
					read := readAction(plan.PRRead)
					another := workerCall{tool: "actions.call", args: `{"action":"github.pr.read","key":"pipelined"}`}
					input := initialize + initialized + read.frame(1) + another.frame(2)
					var output bytes.Buffer
					err := handle(strings.NewReader(input), &output)
					if !strings.Contains(output.String(), "read_already_completed") {
						t.Errorf("pipelined read did not get a terminal denial: %s", &output)
					}
					return err
				}
				calls := tt.calls
				if calls == nil {
					calls = workerCalls(role, true)
				}
				err := attachWorker(ctx, handle, script(calls, tt.extra, nil))
				if tt.attach == "double" {
					_ = handle(nil, nil)
				}
				return err
			}))
			send(t, s, Request{Op: OpRun, GrantID: grant})
			waitRuntime(t, s)
			result := send(t, s, Request{Op: OpReceipt, GrantID: grant})
			if result.Run.State != "failed" || result.Run.Reason != tt.wantReason ||
				slices.Contains(result.Run.Roles, tt.role) || result.Receipt.Used != tt.wantUsed {
				t.Fatalf("bad attachment was accepted: %+v, %+v", result.Run, result.Receipt)
			}
			denied(t, s, Request{Op: OpRun, GrantID: grant}, errRuntimeUsed)
		})
	}
}

func TestRuntimeMCPRejectsApprovalWithValidProposal(t *testing.T) {
	s := openService(t, t.TempDir(), clockTime)
	grant := approveGrant(t, s, true)
	pending := send(t, s, previewReq(false)).Preview
	approval := workerCall{
		tool: "plans.approve",
		args: fmt.Sprintf(`{"version":%d,"digest":%q}`, pending.Version, pending.Digest),
	}
	enableRunner(t, s, runnerFunc(func(ctx context.Context, role string, handle func(io.Reader, io.Writer) error) error {
		if role != plan.PRReader {
			return attachWorker(ctx, handle, script(workerCalls(role, true), "", nil))
		}
		init := strings.Replace(initialize, "test-worker", human, 1)
		var output bytes.Buffer
		err := handle(strings.NewReader(init+initialized+approval.frame(1)), &output)
		if !strings.Contains(output.String(), `"id":1,"error":{"code":-32602`) {
			t.Errorf("expected approval attempt to be rejected at the MCP boundary: %s", &output)
		}
		return err
	}))
	send(t, s, Request{Op: OpRun, GrantID: grant})
	waitRuntime(t, s)
	result := send(t, s, Request{Op: OpReceipt, GrantID: grant})
	if result.Run.State != "failed" || result.Run.Reason != "invalid_worker_protocol" ||
		result.Receipt.Used != 0 || result.Receipt.EndReason != "active" {
		t.Fatalf("bad approval attempt changed the active grant: %+v, %+v", result.Run, result.Receipt)
	}
	nextGrant := fmt.Sprintf("grant-%d", pending.Version)
	denied(t, s, Request{Op: OpReceipt, GrantID: nextGrant}, errGrant)
	if receipt := send(t, s, decisionReq(OpApprove, pending)).Receipt; receipt.RootGrantID != nextGrant {
		t.Fatalf("human approval did not issue the pending grant: %+v", receipt)
	}
}

func TestRuntimeRevocationExpiryAndShutdown(t *testing.T) {
	for _, end := range []string{"revoked", "expired", "cancelled"} {
		t.Run(end, func(t *testing.T) {
			var now atomic.Int64
			now.Store(clockTime().UnixNano())
			s := openService(t, t.TempDir(), func() time.Time { return time.Unix(0, now.Load()) })
			grant := approveGrant(t, s, true)
			prStarted := make(chan struct{})
			release := make(chan struct{})
			cancel := enableRunner(t, s, runnerFunc(func(ctx context.Context, role string, handle func(io.Reader, io.Writer) error) error {
				return attachWorker(ctx, handle, script(workerCalls(role, true), "", func() error {
					if role == plan.PRReader {
						close(prStarted)
						select {
						case <-release:
						case <-ctx.Done():
							return ctx.Err()
						}
					}
					return nil
				}))
			}))
			send(t, s, Request{Op: OpRun, GrantID: grant})
			awaitSignal(t, prStarted)
			live := send(t, s, Request{Op: OpReceipt, GrantID: grant})
			if live.Run.State != "running" || !slices.Equal(live.Run.Roles, []string{plan.Coordinator}) || live.Receipt.Used != 0 {
				t.Fatalf("unexpected live receipt: %+v, %+v", live.Run, live.Receipt)
			}
			denied(t, s, Request{Op: OpRun, GrantID: grant}, errRuntimeBusy)
			now.Add(int64(time.Second))
			next := approveGrant(t, s, false)
			denied(t, s, Request{Op: OpRun, GrantID: next}, errRuntimeBusy)
			switch end {
			case "revoked":
				revoked := send(t, s, Request{Op: OpRevoke, GrantID: grant})
				if revoked.Receipt.EndReason != "revoked" || revoked.Run.State != "running" {
					t.Fatalf("unexpected revoke response: %+v, %+v", revoked.Run, revoked.Receipt)
				}
			case "expired":
				now.Store(live.Receipt.ExpiresAt.UnixNano())
				close(release)
			case "cancelled":
				cancel()
			}
			waitRuntime(t, s)
			result := send(t, s, Request{Op: OpReceipt, GrantID: grant})
			if result.Run.State != "failed" || result.Run.Reason != end ||
				!slices.Equal(result.Run.Roles, []string{plan.Coordinator}) || result.Receipt.Used != 0 {
				t.Fatalf("stopped stream dispatched a call: %+v, %+v", result.Run, result.Receipt)
			}
			if receipt := send(t, s, Request{Op: OpReceipt, GrantID: next}).Receipt; receipt.EndReason != "active" {
				t.Fatalf("affected a different grant: %+v", receipt)
			}
		})
	}
}

func TestRuntimeDoesNotStartAnInactiveGrant(t *testing.T) {
	var now atomic.Int64
	now.Store(clockTime().UnixNano())
	s := openService(t, t.TempDir(), func() time.Time { return time.Unix(0, now.Load()) })
	revoked := approveGrant(t, s, false)
	expired := approveGrant(t, s, true)
	send(t, s, Request{Op: OpRevoke, GrantID: revoked})
	enableRunner(t, s, runnerFunc(func(context.Context, string, func(io.Reader, io.Writer) error) error {
		t.Error("inactive grant reached the runner")
		return nil
	}))
	denied(t, s, Request{Op: OpRun, GrantID: revoked}, errGrant)
	now.Store(clockTime().Add(maxDuration).UnixNano())
	denied(t, s, Request{Op: OpRun, GrantID: expired}, errGrant)
}

func TestRuntimeMCPExposesOnlyBoundScopeAndProjectedData(t *testing.T) {
	s := openService(t, t.TempDir(), clockTime)
	grant := approveGrant(t, s, true)
	expectData := func(want string) func(mcp.Result) {
		return func(result mcp.Result) {
			got, err := json.Marshal(result.Data)
			if err != nil || string(got) != want {
				t.Errorf("unexpected MCP data %s, want %s: %v", got, want, err)
			}
		}
	}
	enableRunner(t, s, runnerFunc(func(ctx context.Context, role string, handle func(io.Reader, io.Writer) error) error {
		var discovery, read string
		switch role {
		case plan.Coordinator:
			discovery = `{"action":"","children":["pr-reader","check-reader"],"role":"coordinator"}`
		case plan.PRReader:
			discovery = `{"action":"github.pr.read","children":[],"role":"pr-reader"}`
			read = `{"pr":{"draft":false,"head":"` + offlineHead + `","title":"Offline review"}}`
		case plan.CheckReader:
			discovery = `{"action":"github.checks.list","children":[],"role":"check-reader"}`
			read = `{"checks":[{"name":"offline","status":"completed"}]}`
		}
		summary := fmt.Sprintf(`{"cap":%d,"deadline":%q,"pr":%d,"repo":%q,"role":%q}`, maxCap,
			clockTime().Add(maxDuration).UTC().Format(time.RFC3339), resource.PR, resource.Repo, role)
		calls := []workerCall{
			{tool: "actions.discover", args: "{}", inspect: expectData(discovery)},
			{tool: "plans.preview", args: "{}", inspect: expectData(summary)},
		}
		actions := workerCalls(role, true)
		if read != "" {
			actions[0].inspect = expectData(read)
		}
		return attachWorker(ctx, handle, script(append(calls, actions...), "", nil))
	}))
	send(t, s, Request{Op: OpRun, GrantID: grant})
	waitRuntime(t, s)
	result := send(t, s, Request{Op: OpReceipt, GrantID: grant})
	if result.Run.State != "completed" || result.Receipt.Used != 2 {
		t.Fatalf("unexpected MCP run: %+v, %+v", result.Run, result.Receipt)
	}
}

func TestRuntimeMCPStopsWhenBudgetIsExhausted(t *testing.T) {
	s := openService(t, t.TempDir(), clockTime)
	request := previewReq(true)
	request.Cap = 1
	p := send(t, s, request).Preview
	grant := send(t, s, decisionReq(OpApprove, p)).Receipt.RootGrantID
	var denial mcp.Result
	enableRunner(t, s, runnerFunc(func(ctx context.Context, role string, handle func(io.Reader, io.Writer) error) error {
		calls := workerCalls(role, true)
		if role == plan.CheckReader {
			calls[0].want = "denied"
			calls[0].inspect = func(result mcp.Result) { denial = result }
		}
		return attachWorker(ctx, handle, script(calls, "", nil))
	}))
	send(t, s, Request{Op: OpRun, GrantID: grant})
	waitRuntime(t, s)
	result := send(t, s, Request{Op: OpReceipt, GrantID: grant})
	if result.Run.State != "failed" || result.Run.Reason != "broker_denied" ||
		!slices.Equal(result.Run.Roles, []string{plan.Coordinator, plan.PRReader}) {
		t.Fatalf("unexpected budget-limited run: %+v", result.Run)
	}
	if denial.Decision != "denied" || denial.Reason != "budget_exhausted" || denial.Data != nil {
		t.Fatalf("unexpected MCP budget denial: %+v", denial)
	}
	receipt := result.Receipt
	if receipt.Used != 1 || len(receipt.Calls) != 2 || len(receipt.Calls[0].Attempts) != 1 ||
		receipt.Calls[1].ActorID != plan.CheckReader || receipt.Calls[1].Reason != denial.Reason ||
		len(receipt.Calls[1].Attempts) != 0 {
		t.Fatalf("budget denial did not reconcile with receipt: %+v", receipt)
	}
}

func TestRuntimeMCPProposesThroughHumanReview(t *testing.T) {
	s := openService(t, t.TempDir(), clockTime)
	approved := send(t, s, previewReq(false)).Preview
	grant := send(t, s, decisionReq(OpApprove, approved)).Receipt.RootGrantID
	var launches []string
	var agentPreview mcp.Result
	enableRunner(t, s, runnerFunc(func(ctx context.Context, role string, handle func(io.Reader, io.Writer) error) error {
		launches = append(launches, role)
		calls := []workerCall{{
			tool: "plans.preview", args: `{"checks":true,"duration_seconds":181,"cap":2}`, want: "needs_approval",
			inspect: func(result mcp.Result) { agentPreview = result },
		}}
		return attachWorker(ctx, handle, script(calls, "", nil))
	}))
	send(t, s, Request{Op: OpRun, GrantID: grant})
	waitRuntime(t, s)
	result := send(t, s, Request{Op: OpReceipt, GrantID: grant})
	p := result.Run.Preview
	if result.Run.State != "needs_approval" || p == nil || result.Run.Reason != "" ||
		!slices.Equal(launches, []string{plan.Coordinator}) || len(result.Run.Roles) != 0 {
		t.Fatalf("unexpected review status: %+v, launches %v", result.Run, launches)
	}
	wirePreview, _ := json.Marshal(agentPreview.Data)
	if want := fmt.Sprintf(`{"digest":%q,"version":%d}`, p.Digest, p.Version); string(wirePreview) != want {
		t.Fatalf("agent did not receive the pending proposal reference: %s, want %s", wirePreview, want)
	}
	if p.Version != approved.Version+1 || !validDigest(p.Digest) || p.Plan.Resource != resource ||
		p.Plan.Cap != 2 || p.Plan.Duration != 181*time.Second || len(p.Plan.Actions) != 2 || len(p.Diff) == 0 {
		t.Fatalf("unexpected pending preview: %+v", p)
	}
	if result.Receipt.Used != 0 || len(result.Receipt.Calls) != 0 || result.Receipt.Cap != approved.Plan.Cap ||
		result.Receipt.Digest != approved.Digest {
		t.Fatalf("proposal changed its active grant: %+v", result.Receipt)
	}
	nextGrant := fmt.Sprintf("grant-%d", p.Version)
	denied(t, s, Request{Op: OpReceipt, GrantID: nextGrant}, errGrant)
	denied(t, s, Request{Op: OpRun, GrantID: grant}, errRuntimeUsed)

	p.Plan.Actions[0].Fields[0] = "modified"
	p.Diff[0] = "modified"
	again := send(t, s, Request{Op: OpReceipt, GrantID: grant}).Run.Preview
	if again.Plan.Actions[0].Fields[0] == "modified" || again.Diff[0] == "modified" {
		t.Fatalf("run status exposed a mutable human preview: %+v", again)
	}
	wrong := decisionReq(OpApprove, again)
	wrong.Digest = approved.Digest
	denied(t, s, wrong, errProposal)
	receipt := send(t, s, decisionReq(OpApprove, again)).Receipt
	if receipt.RootGrantID != nextGrant || receipt.Digest != again.Digest || receipt.Cap != 2 ||
		receipt.Baseline != (plan.VersionRef{Version: approved.Version, Digest: approved.Digest}) {
		t.Fatalf("human approval did not issue the reviewed grant: %+v", receipt)
	}
}

func TestRuntimeMCPRejectsOutOfPolicyProposals(t *testing.T) {
	for _, test := range []struct {
		name  string
		role  string
		first []workerCall
		args  string
		want  string
	}{
		{name: "reader", role: plan.PRReader, args: `{"checks":true,"duration_seconds":60,"cap":2}`, want: "broker_denied"},
		{name: "after delegation", role: plan.Coordinator, first: []workerCall{delegation(plan.PRReader)},
			args: `{"checks":true,"duration_seconds":60,"cap":2}`, want: "broker_denied"},
		{name: "cap", role: plan.Coordinator, args: fmt.Sprintf(`{"checks":true,"duration_seconds":60,"cap":%d}`, maxCap+1), want: "invalid_worker_protocol"},
		{name: "duration", role: plan.Coordinator, args: fmt.Sprintf(`{"checks":true,"duration_seconds":%d,"cap":2}`, int(maxDuration/time.Second)+1),
			want: "invalid_worker_protocol"},
		{name: "resource", role: plan.Coordinator, args: `{"checks":true,"duration_seconds":60,"cap":2,"repo":"outside/scope"}`,
			want: "invalid_worker_protocol"},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := openService(t, t.TempDir(), clockTime)
			grant := approveGrant(t, s, false)
			enableRunner(t, s, runnerFunc(func(ctx context.Context, role string, handle func(io.Reader, io.Writer) error) error {
				calls := workerCalls(role, false)
				if role == test.role {
					want := "denied"
					if test.want == "invalid_worker_protocol" {
						want = "rpc_error"
					}
					calls = append(slices.Clone(test.first), workerCall{tool: "plans.preview", args: test.args, want: want})
				}
				return attachWorker(ctx, handle, script(calls, "", nil))
			}))
			send(t, s, Request{Op: OpRun, GrantID: grant})
			waitRuntime(t, s)
			result := send(t, s, Request{Op: OpReceipt, GrantID: grant})
			if result.Run.State != "failed" || result.Run.Reason != test.want || result.Run.Preview != nil ||
				result.Receipt.Used != 0 {
				t.Fatalf("want failed run with reason %q, no preview, and no usage, got %+v, %+v", test.want, result.Run, result.Receipt)
			}
			if p := send(t, s, previewReq(true)).Preview; p.Version != 2 {
				t.Fatalf("invalid MCP proposal allocated a human preview: %+v", p)
			}
		})
	}
}
