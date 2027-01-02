//go:build linux && !android

package worker

import (
	"context"
	"io"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/optimm/Purrmit/internal/mcp"
	"github.com/optimm/Purrmit/internal/plan"
)

func TestMCPRelayUsesLocalSocketAndFinishesBeforeHostEOF(t *testing.T) {
	scope := mcp.Scope{Role: plan.PRReader, Action: plan.PRRead}
	want := []mcp.Call{{Name: "actions.call", Action: plan.PRRead, Key: "runtime-" + plan.PRRead}}
	testWorkerExchange(t, scope, want, "", func(in io.Reader, out io.Writer) error {
		return withRelay(in, out, func(local io.ReadWriter) error {
			conn := local.(*net.UnixConn)
			addr := conn.RemoteAddr().String()
			if len(addr) == 0 || addr[0] != '@' {
				t.Errorf("expected an abstract Unix socket, got %q", addr)
			}
			return runProtocol(scope.Role, conn, conn)
		})
	})
}

func TestMCPRelayRejectsDifferentProcess(t *testing.T) {
	const testAddress = "AGENT_SECURITY_TEST_RELAY_ADDRESS"
	if addr, ok := os.LookupEnv(testAddress); ok {
		conn, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: addr, Net: "unix"})
		if err != nil {
			t.Fatal(err)
		}
		conn.Close()
		return
	}

	addr := &net.UnixAddr{Name: "@agent-security-test-" + strconv.Itoa(os.Getpid()), Net: "unix"}
	listener, err := net.ListenUnix("unix", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	if err := listener.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestMCPRelayRejectsDifferentProcess$")
	cmd.Env = append(os.Environ(), testAddress+"="+addr.Name)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	conn, acceptErr := listener.AcceptUnix()
	runErr := cmd.Wait()
	if acceptErr != nil || runErr != nil {
		t.Fatalf("accept error = %v, peer error = %v", acceptErr, runErr)
	}
	defer conn.Close()
	if err := verifyRelayPeer(conn); err == nil {
		t.Fatal("relay authenticated a peer in a different process")
	}
}

func TestMCPRelayReturnsWhenHostDisconnectsBeforeReply(t *testing.T) {
	err := withRelay(strings.NewReader(""), io.Discard, func(local io.ReadWriter) error {
		return runProtocol(plan.PRReader, local, local)
	})
	if err != errResponse {
		t.Fatalf("relay error = %v, want %v", err, errResponse)
	}
}
