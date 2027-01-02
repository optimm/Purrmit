package agenthost

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/optimm/Purrmit/internal/agentactivity"
)

const modelHandshake = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"fixture","version":"1"}}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
`

func modelCall(id int) string {
	return fmt.Sprintf("{\"jsonrpc\":\"2.0\",\"id\":%d,\"method\":\"tools/call\",\"params\":{\"name\":\"openai.models.list\"}}\n", id)
}

type actionReaderFixture struct {
	list  func(context.Context) ([]string, error)
	close func()
}

func (fixture actionReaderFixture) Read(ctx context.Context) ([]string, error) {
	return fixture.list(ctx)
}

func (fixture actionReaderFixture) Close() { fixture.close() }

type modelOutput struct{ bytes.Buffer }

func (*modelOutput) Close() error { return nil }

func TestParseModelGrant(t *testing.T) {
	for _, args := range [][]string{
		{"models", "dedicated", "--cap", "1", "--duration", "1s"},
		{"models", "dedicated", "--duration", "15m", "--cap", "10"},
	} {
		grant, err := parseModelGrant(args)
		if err != nil {
			t.Fatalf("%q: %v", args, err)
		}
		prompt := grant.approvalMessage()
		for _, phrase := range []string{"dedicated", "openai.models.list", "https://api.openai.com/v1/models", "send this key to OpenAI", fmt.Sprint(grant.cap), grant.duration.String(), "stdio client", "model IDs", "identity is unverified"} {
			if !strings.Contains(prompt, phrase) {
				t.Errorf("missing %q in approval prompt", phrase)
			}
		}
	}
	for _, args := range [][]string{
		{"models", "INVALID", "--cap", "1", "--duration", "1s"},
		{"models", "key", "--cap", "0", "--duration", "1s"},
		{"models", "key", "--cap", "11", "--duration", "1s"},
		{"models", "key", "--cap", "1", "--duration", "999ms"},
		{"models", "key", "--cap", "1", "--duration", "901s"},
		{"models", "key", "--cap", "1", "--cap", "2"},
		{"models", "key", "--cap", "1", "--approve", "1s"},
		{"models", "key", "--cap", "1", "--duration", "1s", "--confirm"},
	} {
		if _, err := parseModelGrant(args); err == nil {
			t.Errorf("accepted %q", args)
		}
	}
}

func TestModelSessionDecisions(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	privateError := errors.New("private-upstream-body")
	for _, tc := range []struct {
		name           string
		calls          string
		approved       bool
		openErr        error
		upstreamErr    error
		wantResult     string
		wantAudit      string
		wantApprovals  int
		wantOpens      int
		wantDispatches int
		wantClose      bool
	}{
		{name: "discovery only", calls: `{"jsonrpc":"2.0","id":2,"method":"tools/list"}` + "\n", wantResult: "openai.models.list"},
		{name: "denied", calls: modelCall(2) + modelCall(3), wantResult: "approval_denied", wantAudit: "attempts=0 cap=1", wantApprovals: 1},
		{name: "vault error", calls: modelCall(2), approved: true, openErr: privateError, wantResult: "vault_unavailable", wantAudit: "attempts=0 cap=1", wantApprovals: 1, wantOpens: 1},
		{name: "upstream error", calls: modelCall(2) + modelCall(3), approved: true, upstreamErr: privateError, wantResult: "upstream_unavailable", wantAudit: "reason=upstream_unavailable attempts=1 cap=1", wantApprovals: 1, wantOpens: 1, wantDispatches: 1, wantClose: true},
		{name: "cap", calls: modelCall(2) + modelCall(3), approved: true, wantResult: "cap_exhausted", wantAudit: "reason=cap_exhausted attempts=1 cap=1", wantApprovals: 1, wantOpens: 1, wantDispatches: 1, wantClose: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var approvals, opens, dispatches, closes int
			var audit bytes.Buffer
			out := &modelOutput{}
			grant := agentGrant{name: "dedicated", cap: 1, duration: 5 * time.Second}
			input := io.NopCloser(strings.NewReader(modelHandshake + tc.calls))
			err := serveAgentSession(context.Background(), grant, noCredentialPolicy, input, out, &audit,
				func(_ context.Context, got agentGrant) bool {
					approvals++
					if got != grant {
						t.Errorf("prompt received %+v, want %+v", got, grant)
					}
					return tc.approved
				}, nil, func(got agentGrant) (actionReader, error) {
					opens++
					if got != grant || approvals != 1 || !tc.approved {
						t.Errorf("unexpected open of %q after %d approvals", got.name, approvals)
					}
					if tc.openErr != nil {
						return nil, tc.openErr
					}
					return actionReaderFixture{
						list: func(context.Context) ([]string, error) {
							dispatches++
							return []string{"fixture-model"}, tc.upstreamErr
						},
						close: func() { closes++ },
					}, nil
				})
			if err != nil || approvals != tc.wantApprovals || opens != tc.wantOpens || dispatches != tc.wantDispatches || closes > 1 || (closes == 1) != tc.wantClose {
				t.Fatalf("err %v, approval %d, opens %d, dispatches %d, closes %d", err, approvals, opens, dispatches, closes)
			}
			if !strings.Contains(out.String(), tc.wantResult) || !strings.Contains(audit.String(), tc.wantAudit) {
				t.Errorf("stdout %s, audit %s", out, &audit)
			}
			if strings.Contains(out.String()+audit.String(), privateError.Error()) || strings.Contains(audit.String(), "fixture-model") {
				t.Errorf("private payload leaked: stdout %s, audit %s", out, &audit)
			}
			if strings.Contains(out.String(), "fixture-model") != (tc.name == "cap") {
				t.Errorf("unexpected result data: %s", out)
			}
		})
	}
}

func TestModelSessionExpiryAndInterrupt(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, tc := range []struct {
		name        string
		interrupt   bool
		blockFlight bool
	}{
		{name: "expiry idle"},
		{name: "expiry in flight", blockFlight: true},
		{name: "interrupt in flight", interrupt: true, blockFlight: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			input, client := io.Pipe()
			defer client.Close()
			serverOutput, output := io.Pipe()
			defer serverOutput.Close()
			defer output.Close()
			started := make(chan struct{})
			closed := make(chan struct{})
			done := make(chan error, 1)
			var audit bytes.Buffer
			duration := 200 * time.Millisecond
			if tc.interrupt {
				duration = 5 * time.Second
			}
			go func() {
				done <- serveAgentSession(ctx, agentGrant{name: "key", cap: 2, duration: duration}, noCredentialPolicy, input, output, &audit,
					func(context.Context, agentGrant) bool { return true }, nil, func(agentGrant) (actionReader, error) {
						return actionReaderFixture{
							list: func(callCtx context.Context) ([]string, error) {
								close(started)
								if tc.blockFlight {
									<-callCtx.Done()
								}
								return []string{"fixture-model"}, nil
							},
							close: func() { close(closed) },
						}, nil
					})
			}()
			responses := make(chan string, 2)
			go func() {
				r := bufio.NewScanner(serverOutput)
				for r.Scan() {
					responses <- r.Text()
				}
				close(responses)
			}()
			if _, err := io.WriteString(client, modelHandshake+modelCall(2)); err != nil {
				t.Fatal(err)
			}
			select {
			case <-started:
			case <-time.After(2 * time.Second):
				t.Fatal("dispatch did not start")
			}
			if tc.interrupt {
				cancel()
			}
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("session did not stop")
			}
			select {
			case <-closed:
			default:
				t.Fatal("credential reader was not closed")
			}
			_ = output.Close()
			var got string
			for response := range responses {
				got += response
			}
			if strings.Contains(got, "fixture-model") == tc.blockFlight {
				t.Errorf("unexpected result after shutdown: %s", got)
			}
			if tc.blockFlight {
				want := "expired"
				if tc.interrupt {
					want = "interrupted"
				}
				if !strings.Contains(audit.String(), "reason="+want+" attempts=1 cap=2") {
					t.Errorf("wrong audit: %s", &audit)
				}
			}
		})
	}
}

func TestModelSessionExpiryIncludesOpeningVault(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	opening := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	closed := make(chan struct{})
	dispatched := make(chan struct{}, 1)
	done := make(chan error, 1)
	var audit bytes.Buffer
	go func() {
		done <- serveAgentSession(context.Background(), agentGrant{name: "key", cap: 1, duration: 200 * time.Millisecond}, noCredentialPolicy,
			io.NopCloser(strings.NewReader(modelHandshake+modelCall(2))), &modelOutput{}, &audit,
			func(context.Context, agentGrant) bool { return true }, nil, func(agentGrant) (actionReader, error) {
				close(opening)
				<-release
				return actionReaderFixture{
					list: func(context.Context) ([]string, error) {
						dispatched <- struct{}{}
						return nil, nil
					},
					close: func() { close(closed) },
				}, nil
			})
	}()
	select {
	case <-opening:
	case <-time.After(2 * time.Second):
		t.Fatal("vault open did not start")
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("expiry waited for the vault")
	}
	if !strings.Contains(audit.String(), "reason=expired attempts=0 cap=1") {
		t.Errorf("wrong audit: %s", &audit)
	}
	unblock()
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("late credential reader was not closed")
	}
	select {
	case <-dispatched:
		t.Fatal("late credential reader dispatched")
	default:
	}
}

func TestModelSessionRevocationAndStorageLoss(t *testing.T) {
	for _, mode := range []string{"idle", "during request", "before finish", "storage unavailable"} {
		t.Run(mode, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			input, client := io.Pipe()
			defer client.Close()
			serverOutput, output := io.Pipe()
			defer serverOutput.Close()
			defer output.Close()
			started := make(chan struct{})
			closed := make(chan struct{})
			release := make(chan struct{})
			done := make(chan error, 1)
			go func() {
				done <- serveAgentSession(ctx, agentGrant{name: "dedicated", cap: 2, duration: 5 * time.Second}, noCredentialPolicy, input, output, io.Discard,
					func(context.Context, agentGrant) bool { return true }, nil, func(agentGrant) (actionReader, error) {
						return actionReaderFixture{
							list: func(callCtx context.Context) ([]string, error) {
								close(started)
								switch mode {
								case "during request", "storage unavailable":
									<-callCtx.Done()
								case "before finish":
									select {
									case <-release:
									case <-callCtx.Done():
									}
								}
								return []string{"fixture-model"}, nil
							},
							close: func() { close(closed) },
						}, nil
					})
			}()
			responses := make(chan string, 2)
			go func() {
				defer close(responses)
				scanner := bufio.NewScanner(serverOutput)
				for scanner.Scan() {
					responses <- scanner.Text()
				}
			}()
			if _, err := io.WriteString(client, modelHandshake+modelCall(2)); err != nil {
				t.Fatal(err)
			}
			select {
			case <-started:
			case <-time.After(2 * time.Second):
				t.Fatal("dispatch did not start")
			}
			if mode == "idle" {
				<-responses // initialize
				select {
				case result := <-responses:
					if !strings.Contains(result, "fixture-model") {
						t.Fatalf("missing completed response: %s", result)
					}
				case <-time.After(2 * time.Second):
					t.Fatal("first response did not arrive")
				}
			}
			sessions, err := agentactivity.List()
			if err != nil || len(sessions) != 1 {
				t.Fatalf("expected one active session, got %+v, %v", sessions, err)
			}
			session := sessions[0]
			if session.Agent != "unverified" || session.Profile != "" || session.Credential != "dedicated" ||
				session.Method != "GET" || session.Action != "openai.models.list" || session.Attempts != 1 {
				t.Fatalf("unexpected charged session: %+v", session)
			}
			wantError := agentactivity.ErrRevoked
			if mode == "storage unavailable" {
				wantError = agentactivity.ErrUnavailable
				if err := os.Chmod(filepath.Join(home, ".purrmit", "activity"), 0755); err != nil {
					t.Fatal(err)
				}
			} else if err := agentactivity.Revoke(session.ID); err != nil {
				t.Fatal(err)
			}
			close(release)
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("MCP session did not stop")
			}
			select {
			case <-closed:
			default:
				t.Fatal("session shutdown did not close credential reader")
			}
			_ = output.Close()
			for response := range responses {
				if strings.Contains(response, "fixture-model") {
					t.Fatalf("released response after session became unavailable: %s", response)
				}
			}
			if err := agentactivity.Check(session.ID); !errors.Is(err, wantError) {
				t.Fatalf("session check = %v, want %v", err, wantError)
			}
		})
	}
}

func TestModelSessionActivityUnavailableBeforeVault(t *testing.T) {
	t.Setenv("HOME", "")
	opened := false
	out := &modelOutput{}
	input := io.NopCloser(strings.NewReader(modelHandshake + modelCall(2)))
	err := serveAgentSession(context.Background(), agentGrant{name: "dedicated", cap: 2, duration: time.Second}, noCredentialPolicy, input, out, io.Discard,
		func(context.Context, agentGrant) bool { return true }, nil, func(agentGrant) (actionReader, error) {
			opened = true
			return nil, errors.New("unexpected vault access")
		})
	if err != nil || opened || !strings.Contains(out.String(), "activity_unavailable") {
		t.Fatalf("err %v, opened vault %t, output %s", err, opened, out)
	}
}
