//go:build darwin && cgo

package agenthost

import (
	"context"
	"io"
	"os"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestModelSessionExpiresOnIdleOSPipe(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	// Raw OS pipes begin in blocking mode, as inherited MCP stdin does.
	var fd [2]int
	if err := unix.Pipe(fd[:]); err != nil {
		t.Fatal(err)
	}
	inherited := os.NewFile(uintptr(fd[0]), "stdin")
	client := os.NewFile(uintptr(fd[1]), "client")
	defer inherited.Close()
	defer client.Close()
	stdin, finish, err := interruptibleModelFile(inherited, true)
	if err != nil {
		t.Fatal(err)
	}
	defer finish()
	started := make(chan struct{})
	closed := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- serveAgentSession(context.Background(), agentGrant{name: "key", cap: 2, duration: 200 * time.Millisecond}, noCredentialPolicy,
			stdin, &modelOutput{}, io.Discard, func(context.Context, agentGrant) bool { return true }, nil, func(agentGrant) (actionReader, error) {
				return actionReaderFixture{
					list: func(context.Context) ([]string, error) {
						close(started)
						return []string{"model"}, nil
					},
					close: func() { close(closed) },
				}, nil
			})
	}()
	if _, err := io.WriteString(client, modelHandshake+modelCall(2)); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("dispatch did not start")
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("session stayed blocked on idle stdin")
	}
	select {
	case <-closed:
	default:
		t.Fatal("credential reader was not closed")
	}
	finish()
	flags, err := unix.FcntlInt(inherited.Fd(), unix.F_GETFL, 0)
	if err != nil || flags&unix.O_NONBLOCK != 0 {
		t.Fatalf("inherited pipe flags not restored: %x, %v", flags, err)
	}
}
