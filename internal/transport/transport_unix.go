//go:build (darwin && !ios) || (linux && !android)

package transport

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/optimm/Purrmit/internal/control"
	"golang.org/x/sys/unix"
)

const (
	connectionTimeout = 5 * time.Second
	// A read job can take up to 30 seconds before returning its receipt.
	readReplyTimeout = 35 * time.Second
	maxConnections   = 16
)

type peerUIDReader func(*net.UnixConn) (uint32, error)

// Serve holds an exclusive lock on dir from before service initialization
// until after the listener and any in-flight request have stopped.
// The handler must support concurrent requests.
func Serve(ctx context.Context, dir string, factory func(human string) (func(control.Request) (control.Response, error), error)) error {
	return ServeWithShutdown(ctx, dir, factory, nil)
}

// ServeWithShutdown allows the service to cancel its jobs before waiting for
// active handlers to return. It holds the directory lock throughout shutdown.
func ServeWithShutdown(ctx context.Context, dir string, factory func(human string) (func(control.Request) (control.Response, error), error), shutdown func()) error {
	return serve(ctx, dir, factory, systemPeerUID, shutdown)
}

func serve(ctx context.Context, dir string, factory func(string) (func(control.Request) (control.Response, error), error), readUID peerUIDReader, shutdown func()) (serveErr error) {
	if ctx.Err() != nil {
		return nil
	}
	if factory == nil {
		return errors.New("control service factory is missing")
	}
	state, err := openState(dir, true)
	if err != nil {
		return err
	}
	defer unix.Close(state.fd)
	if err := state.lock(); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	var connections sync.WaitGroup
	defer func() {
		cancel()
		if shutdown != nil {
			shutdown()
		}
		connections.Wait()
	}()
	if err := state.clearStaleSocket(ctx); err != nil {
		return err
	}
	human := "uid-" + strconv.FormatUint(uint64(state.stat.Uid), 10)
	handle, err := factory(human)
	if err != nil {
		return err
	}
	if handle == nil {
		return errors.New("control service handler is missing")
	}
	if ctx.Err() != nil {
		return nil
	}
	if err := state.verifyPath(); err != nil {
		return err
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: state.socketPath(), Net: "unix"})
	if err != nil {
		return fmt.Errorf("listen on control socket: %w", err)
	}
	listener.SetUnlinkOnClose(false)
	socket, err := state.socket()
	if err != nil {
		listener.Close()
		return fmt.Errorf("inspect new control socket: %w", err)
	}
	defer func() {
		listener.Close()
		serveErr = errors.Join(serveErr, state.removeSocket(socket))
	}()
	if err := unix.Fchmodat(state.fd, socketName, 0600, 0); err != nil {
		return fmt.Errorf("set control socket permissions: %w", err)
	}
	ready, err := state.socket()
	if err != nil || !sameInode(socket, ready) || ready.Mode&07777 != 0600 {
		return errors.New("control socket changed while setting mode 0600")
	}
	stop := context.AfterFunc(ctx, func() { listener.Close() })
	defer stop()
	slots := make(chan struct{}, maxConnections)
	for {
		conn, err := listener.AcceptUnix()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("accept control connection: %w", err)
		}
		select {
		case slots <- struct{}{}:
			connections.Add(1)
			go func() {
				defer connections.Done()
				defer func() { <-slots }()
				serveConnection(ctx, conn, state.stat.Uid, handle, readUID)
			}()
		default:
			conn.Close()
		}
	}
}

func serveConnection(ctx context.Context, conn *net.UnixConn, uid uint32, handle func(control.Request) (control.Response, error), readUID peerUIDReader) {
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	if conn.SetDeadline(time.Now().Add(connectionTimeout)) != nil || verifyPeer(conn, uid, readUID) != nil {
		return
	}
	reply := wireReply{Error: errRequestFailed.Error()}
	req, err := readRequest(conn)
	if err == nil && ctx.Err() == nil {
		if req.Op == control.OpRead && conn.SetWriteDeadline(time.Now().Add(readReplyTimeout)) != nil {
			return
		}
		response, err := handle(req)
		if err != nil {
			reply.Error = control.PublicError(err)
		} else {
			reply = wireReply{Response: &response}
		}
	}
	data, err := encodeMessage(reply, maxResponseBytes)
	if err != nil {
		data, _ = encodeMessage(wireReply{Error: errRequestFailed.Error()}, maxResponseBytes)
	}
	conn.Write(data)
}

// Call sends one request after verifying the peer against the owner of dir.
func Call(ctx context.Context, dir string, req control.Request) (control.Response, error) {
	return call(ctx, dir, req, systemPeerUID)
}

func call(ctx context.Context, dir string, req control.Request, readUID peerUIDReader) (resp control.Response, callErr error) {
	replyTimeout := connectionTimeout
	if req.Op == control.OpRead {
		replyTimeout += readReplyTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, replyTimeout)
	defer cancel()
	defer func() {
		if callErr != nil && ctx.Err() != nil {
			callErr = ctx.Err()
		}
	}()
	state, err := openState(dir, false)
	if err != nil {
		return resp, err
	}
	defer unix.Close(state.fd)
	socket, err := state.socket()
	if err != nil {
		return resp, fmt.Errorf("inspect control socket: %w", err)
	}
	if socket.Mode&07777 != 0600 {
		return resp, errors.New("control socket must have mode 0600")
	}
	if err := state.verifyPath(); err != nil {
		return resp, err
	}
	data, err := encodeMessage(req, maxRequestBytes)
	if err != nil {
		return resp, err
	}
	dial := net.Dialer{}
	connectCtx := ctx
	if req.Op == control.OpRead {
		var cancelConnect context.CancelFunc
		connectCtx, cancelConnect = context.WithTimeout(ctx, connectionTimeout)
		defer cancelConnect()
	}
	connected, err := dial.DialContext(connectCtx, "unix", state.socketPath())
	if err != nil {
		return resp, fmt.Errorf("connect to control socket: %w", err)
	}
	conn := connected.(*net.UnixConn)
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	deadline, _ := connectCtx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		return resp, err
	}
	if err := verifyPeer(conn, state.stat.Uid, readUID); err != nil {
		return resp, err
	}
	if _, err := conn.Write(data); err != nil {
		return resp, err
	}
	if err := conn.CloseWrite(); err != nil {
		return resp, err
	}
	if req.Op == control.OpRead {
		if err := conn.SetReadDeadline(time.Now().Add(readReplyTimeout)); err != nil {
			return resp, err
		}
	}
	return readResponse(conn)
}

func verifyPeer(conn *net.UnixConn, expected uint32, readUID peerUIDReader) error {
	uid, err := readUID(conn)
	if err != nil {
		return errors.New("could not verify control peer credentials")
	}
	if uid != expected {
		return errors.New("control peer UID does not match directory owner")
	}
	return nil
}

func systemPeerUID(conn *net.UnixConn) (uint32, error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return 0, err
	}
	var uid uint32
	var verifyErr error
	if err := raw.Control(func(fd uintptr) { uid, verifyErr = socketPeerUID(int(fd)) }); err != nil {
		return 0, err
	}
	return uid, verifyErr
}
