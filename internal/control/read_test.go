//go:build cgo && unix

package control

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/optimm/Purrmit/internal/github"
	"github.com/optimm/Purrmit/internal/plan"
)

func enableHumanReads(t *testing.T, s *Service) context.CancelFunc {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	if err := s.EnableHumanReads(ctx); err != nil {
		t.Fatal(err)
	}
	return cancel
}

func approveHumanRead(t *testing.T, s *Service, checks bool, cap int) (*plan.Preview, string) {
	t.Helper()
	req := previewReq(checks)
	req.HumanOnly = true
	req.Cap = cap
	preview := send(t, s, req).Preview
	return preview, send(t, s, decisionReq(OpApprove, preview)).Receipt.RootGrantID
}

func TestHumanReadProjectionScopeAndSingleUse(t *testing.T) {
	dir := t.TempDir()
	s := openService(t, dir, clockTime)
	enableHumanReads(t, s)
	agentGrant := approveGrant(t, s, false)
	denied(t, s, Request{Op: OpRead, GrantID: agentGrant}, errGrant)
	enableRunner(t, s, runnerFunc(func(context.Context, string, func(io.Reader, io.Writer) error) error {
		t.Error("human grant reached the runner")
		return nil
	}))
	for _, checks := range []bool{false, true} {
		preview, grant := approveHumanRead(t, s, checks, maxCap)
		actions := []string{plan.PRRead}
		if checks {
			actions = append(actions, plan.ChecksList)
		}
		roles := preview.Plan.Roles
		if len(roles) != 1 || roles[0].ID != human || roles[0].Parent != "" ||
			len(roles[0].Delegate) != 0 || !slices.Equal(roles[0].Perform, slices.Sorted(slices.Values(actions))) {
			t.Fatalf("unexpected human roles: %+v", roles)
		}
		denied(t, s, Request{Op: OpRead, GrantID: grant, HumanOnly: true}, errInvalidRequest)
		denied(t, s, Request{Op: OpRead, GrantID: grant, Repo: resource.Repo}, errInvalidRequest)
		denied(t, s, Request{Op: OpRun, GrantID: grant}, errGrant)
		read := Request{Op: OpRead, GrantID: grant}
		response := send(t, s, read)
		if response.Read == nil || response.Read.PR == nil || response.Run != nil {
			t.Fatalf("unexpected read response: %+v", response)
		}
		data, err := json.Marshal(response.Read)
		want := `{"pr":{"title":"Offline review","draft":false,"head":"` + offlineHead + `"}`
		if checks {
			want += `,"checks":[{"name":"offline","status":"completed"}]`
		}
		if err != nil || string(data) != want+"}" {
			t.Fatalf("projected read = %s, %v", data, err)
		}
		receipt := response.Receipt
		if receipt == nil || !receipt.RuntimeUsed || receipt.Pin != offlineHead || receipt.Used != len(actions) || len(receipt.Calls) != len(actions) {
			t.Fatalf("unexpected direct receipt: %+v", receipt)
		}
		for i, call := range receipt.Calls {
			if call.GrantID != grant+"-"+human || call.ActorID != human || call.Resource != resource || call.Action != actions[i] ||
				call.Decision != "ok" || call.Pin != offlineHead || len(call.Attempts) != 1 {
				t.Fatalf("unexpected direct call: %+v", call)
			}
		}
		denied(t, s, read, errRuntimeUsed)
		send(t, s, Request{Op: OpRevoke, GrantID: grant})
	}
	s = openService(t, dir, clockTime)
	enableHumanReads(t, s)
	for _, grant := range []string{"grant-2", "grant-3"} {
		denied(t, s, Request{Op: OpRead, GrantID: grant}, errRuntimeUsed)
		stored := send(t, s, Request{Op: OpReceipt, GrantID: grant})
		if stored.Read != nil || !stored.Receipt.RuntimeUsed {
			t.Fatalf("unexpected restarted receipt: %+v", stored)
		}
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		data, err := os.ReadFile(filepath.Join(dir, file.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(data, []byte("Offline review")) {
			t.Fatalf("projected title persisted in %s", file.Name())
		}
	}
}

func TestHumanReadWithholdsPRWhenChecksExceedBudget(t *testing.T) {
	s := openService(t, t.TempDir(), clockTime)
	enableHumanReads(t, s)
	_, grant := approveHumanRead(t, s, true, 1)
	resp := send(t, s, Request{Op: OpRead, GrantID: grant})
	if resp.Read != nil || resp.Receipt == nil || resp.Receipt.Used != 1 || len(resp.Receipt.Calls) != 2 ||
		resp.Receipt.Calls[0].Decision != "ok" || resp.Receipt.Calls[1].Reason != "budget_exhausted" ||
		len(resp.Receipt.Calls[1].Attempts) != 0 {
		t.Fatalf("budget failure returned data or misreported usage: %+v, %+v", resp.Read, resp.Receipt)
	}
}

func TestHumanReadWithholdsLateDataAfterRevocationOrShutdown(t *testing.T) {
	for _, end := range []string{"revoked", "shutdown"} {
		t.Run(end, func(t *testing.T) {
			app := github.AppConfig{AppID: 1, InstallationID: 2, RepositoryID: 3}
			s, err := NewWithGitHubApp(t.TempDir(), human, resource, clockTime, app)
			if err != nil {
				t.Fatal(err)
			}
			cancel := enableHumanReads(t, s)
			_, grant := approveHumanRead(t, s, true, maxCap)
			entered := make(chan struct{})
			s.newApp = func(ctx context.Context, cfg github.AppConfig, bound plan.Resource, checks bool) (github.Adapter, error) {
				deadline, ok := ctx.Deadline()
				if cfg != app || bound != resource || !checks || !ok || time.Until(deadline) > maxRuntime {
					t.Error("adapter did not bind to the approved configuration and timeout")
				}
				return adapterFunc(func(req github.Request) (github.Response, error) {
					if req.Action == plan.PRRead {
						return github.Response{Head: offlineHead, Title: "withheld"}, nil
					}
					if req.Action != plan.ChecksList || req.Resource != resource || req.Page != 1 || req.Head != offlineHead {
						t.Errorf("unexpected checks scope: %+v", req)
					}
					close(entered)
					<-ctx.Done()
					return github.Response{Head: offlineHead, Checks: []github.Check{{Name: "withheld", Status: "completed"}}}, nil
				}), nil
			}
			var reply Response
			var replyErr error
			done := make(chan struct{})
			go func() {
				defer close(done)
				reply, replyErr = s.Handle(Request{Op: OpRead, GrantID: grant})
			}()
			awaitSignal(t, entered)
			var active Response
			checked := make(chan struct{})
			go func() {
				defer close(checked)
				active, err = s.Handle(Request{Op: OpReceipt, GrantID: grant})
				if _, busy := s.Handle(Request{Op: OpRead, GrantID: grant}); busy != errRuntimeBusy {
					t.Errorf("concurrent direct read returned %v", busy)
				}
				if end == "revoked" {
					if _, err := s.Handle(Request{Op: OpRevoke, GrantID: grant}); err != nil {
						t.Error(err)
					}
				} else {
					cancel()
				}
			}()
			awaitSignal(t, checked)
			if err != nil || active.Receipt == nil || active.Receipt.Used != 2 || active.Read != nil {
				t.Fatalf("in-flight receipt returned %+v, %v", active, err)
			}
			waitRuntime(t, s)
			awaitSignal(t, done)
			if replyErr != nil || reply.Read != nil || reply.Receipt == nil || len(reply.Receipt.Calls) != 2 ||
				!reply.Receipt.Calls[1].Suppressed || (end == "revoked" && reply.Receipt.EndReason != end) {
				t.Fatalf("late data escaped suppression: %+v, %+v, %v", reply.Read, reply.Receipt, replyErr)
			}
		})
	}
}
