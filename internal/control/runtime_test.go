//go:build cgo && unix

package control

import (
	"bufio"
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agent-security/internal/plan"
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

func workerCommand(role string) string {
	switch role {
	case plan.Coordinator:
		return "DELEGATE\n"
	case plan.PRReader:
		return "CALL " + plan.PRRead + "\n"
	case plan.CheckReader:
		return "CALL " + plan.ChecksList + "\n"
	}
	return "unexpected role\n"
}

func script(command, extra string, afterStart func() error) func(io.Reader, io.Writer) error {
	return func(input io.Reader, output io.Writer) error {
		reader := bufio.NewReader(input)
		if _, err := io.WriteString(output, "READY\n"); err != nil {
			return err
		}
		if line, err := reader.ReadString('\n'); err != nil || line != "START\n" {
			return errors.New("expected START")
		}
		if afterStart != nil {
			if err := afterStart(); err != nil {
				return err
			}
		}
		if _, err := io.WriteString(output, command); err != nil {
			return err
		}
		if line, err := reader.ReadString('\n'); err != nil || line != "OK\n" {
			return errors.New("expected OK")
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
				return attachWorker(ctx, handle, script(workerCommand(role), "", nil))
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
		command    string
		extra      string
		attach     string
		wantUsed   int
		wantReason string
	}{
		{"coordinator spoof", plan.Coordinator, "DELEGATE uid-501 grant-1\n", "", "", 0, "invalid_worker_protocol"},
		{"sibling action", plan.PRReader, "CALL " + plan.ChecksList + "\n", "", "", 0, "invalid_worker_protocol"},
		{"human operation", plan.PRReader, "REVOKE grant-1\n", "", "", 0, "invalid_worker_protocol"},
		{"extra command", plan.PRReader, "", "CALL " + plan.PRRead + "\n", "", 1, "invalid_worker_protocol"},
		{"pipelined command", plan.PRReader, "CALL " + plan.PRRead + "\nCALL " + plan.PRRead + "\n", "", "", 0, "invalid_worker_protocol"},
		{"oversized command", plan.PRReader, strings.Repeat("a", 256) + "\n", "", "", 0, "invalid_worker_protocol"},
		{"nil attachment", plan.Coordinator, "", "", "nil", 0, "invalid_worker_protocol"},
		{"double attachment", plan.PRReader, "", "", "double", 1, "invalid_worker_protocol"},
		{"no attachment", plan.Coordinator, "", "", "none", 0, "launcher_failed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			s := openService(t, dir, clockTime)
			grant := approveGrant(t, s, true)
			enableRunner(t, s, runnerFunc(func(ctx context.Context, role string, handle func(io.Reader, io.Writer) error) error {
				if role != tt.role {
					return attachWorker(ctx, handle, script(workerCommand(role), "", nil))
				}
				switch tt.attach {
				case "nil":
					return handle(nil, nil)
				case "none":
					return nil
				}
				command := tt.command
				if command == "" {
					command = workerCommand(role)
				}
				err := attachWorker(ctx, handle, script(command, tt.extra, nil))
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
				return attachWorker(ctx, handle, script(workerCommand(role), "", func() error {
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
