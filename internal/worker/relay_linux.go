//go:build linux && !android

package worker

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"

	"github.com/optimm/Purrmit/internal/mcp"
	"golang.org/x/sys/unix"
)

func withRelay(hostIn io.Reader, hostOut io.Writer, script func(io.ReadWriter) error) error {
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return errors.New("cannot allocate worker MCP address")
	}
	// The abstract socket lives in this container's network namespace.
	addr := &net.UnixAddr{Name: "@agent-security-" + hex.EncodeToString(nonce[:]), Net: "unix"}
	listener, err := net.ListenUnix("unix", addr)
	if err != nil {
		return errors.New("cannot listen on worker MCP socket")
	}
	defer listener.Close()
	local, err := net.DialUnix("unix", nil, addr)
	if err != nil {
		return errors.New("cannot connect to worker MCP socket")
	}
	defer local.Close()
	relay, err := listener.AcceptUnix()
	if err != nil {
		return errors.New("cannot accept worker MCP connection")
	}
	defer relay.Close()
	listener.Close()
	if err := verifyRelayPeer(relay); err != nil {
		return err
	}

	done := make(chan error, 1)
	go func() {
		defer relay.Close()
		done <- relayFrames(relay, hostIn, hostOut)
	}()
	scriptErr := script(local)
	local.Close()
	relayErr := <-done
	if scriptErr != nil {
		return scriptErr
	}
	return relayErr
}

func verifyRelayPeer(conn *net.UnixConn) error {
	raw, err := conn.SyscallConn()
	if err != nil {
		return errors.New("cannot inspect worker MCP peer")
	}
	var cred *unix.Ucred
	var credErr error
	err = raw.Control(func(fd uintptr) {
		cred, credErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	})
	if err != nil || credErr != nil || cred == nil || int(cred.Pid) != os.Getpid() ||
		int(cred.Uid) != os.Geteuid() || int(cred.Gid) != os.Getegid() {
		return errors.New("worker MCP peer is not the worker process")
	}
	return nil
}

// The scripted client sends one request at a time. The relay reads host input
// only for a request with an ID, so worker exit does not depend on host EOF.
func relayFrames(local io.ReadWriter, hostIn io.Reader, hostOut io.Writer) error {
	requests := bufio.NewReaderSize(local, mcp.MaxRequestBytes)
	responses := bufio.NewReaderSize(hostIn, mcp.MaxResponseBytes)
	for {
		frame, err := readFrame(requests, mcp.MaxRequestBytes)
		if err == io.EOF {
			return nil
		}
		var header struct {
			ID json.RawMessage `json:"id"`
		}
		if err != nil || decodeObject(frame, &header) != nil || writeFrame(hostOut, frame) != nil {
			return errRequest
		}
		if len(header.ID) == 0 {
			continue
		}
		reply, err := readFrame(responses, mcp.MaxResponseBytes)
		if err != nil || writeFrame(local, reply) != nil {
			return errResponse
		}
	}
}
