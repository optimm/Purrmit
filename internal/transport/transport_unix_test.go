//go:build (darwin && !ios) || (linux && !android)

package transport

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/optimm/Purrmit/internal/control"
	"github.com/optimm/Purrmit/internal/plan"
)

var rejectRequest = control.Request{Op: control.OpReject, Version: 7, Digest: "digest"}

func testState(t *testing.T) string {
	t.Helper()
	// Keep below the Unix socket path limit even when subtest names are long.
	parent, err := os.MkdirTemp("/tmp", "agent-control-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(parent) })
	return filepath.Join(parent, "state")
}

func testHandle(req control.Request) (control.Response, error) {
	return control.Response{Rejected: req.Version}, nil
}

func testFactory(string) (func(control.Request) (control.Response, error), error) {
	return testHandle, nil
}

func startServer(t *testing.T, dir string, factory func(string) (func(control.Request) (control.Response, error), error), readUID peerUIDReader) func() {
	t.Helper()
	return startServerWithShutdown(t, dir, factory, readUID, nil)
}

func startServerWithShutdown(t *testing.T, dir string, factory func(string) (func(control.Request) (control.Response, error), error), readUID peerUIDReader, shutdown func()) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	finished := make(chan struct{})
	var serveErr error
	go func() {
		serveErr = serve(ctx, dir, factory, readUID, shutdown)
		close(finished)
	}()
	stop := func() {
		t.Helper()
		cancel()
		select {
		case <-finished:
			if serveErr != nil {
				t.Errorf("stop broker: %v", serveErr)
			}
		case <-time.After(2 * time.Second):
			t.Error("broker did not stop")
		}
	}
	t.Cleanup(stop)
	timeout := time.NewTimer(2 * time.Second)
	defer timeout.Stop()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		info, err := os.Lstat(filepath.Join(dir, socketName))
		if err == nil && info.Mode() == os.ModeSocket|0600 {
			return stop
		}
		select {
		case <-finished:
			t.Fatalf("broker exited at startup: %v", serveErr)
		case <-timeout.C:
			t.Fatal("broker did not create its socket")
		case <-ticker.C:
		}
	}
}

func TestServeOwnerOnlyAndCleanStop(t *testing.T) {
	dir := testState(t)
	if _, err := Call(context.Background(), dir, rejectRequest); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("client with missing state: %v", err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("client created state: %v", err)
	}
	human := make(chan string, 1)
	stop := startServer(t, dir, func(profile string) (func(control.Request) (control.Response, error), error) {
		human <- profile
		return testHandle, nil
	}, systemPeerUID)
	if got, want := <-human, fmt.Sprintf("uid-%d", os.Geteuid()); got != want {
		t.Errorf("profile = %q, want %q", got, want)
	}
	info, err := os.Stat(dir)
	if err != nil || info.Mode() != os.ModeDir|0700 {
		t.Fatalf("state directory mode: %v, %v", info, err)
	}
	resp, err := Call(context.Background(), dir, rejectRequest)
	if err != nil || resp.Rejected != rejectRequest.Version {
		t.Fatalf("authenticated response: %+v, %v", resp, err)
	}
	if err := Serve(context.Background(), dir, func(string) (func(control.Request) (control.Response, error), error) {
		t.Error("second broker initialized its service")
		return nil, nil
	}); err == nil {
		t.Error("second broker acquired the directory")
	}
	idle, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: filepath.Join(dir, socketName), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer idle.Close()
	stop()
	if _, err := os.Lstat(filepath.Join(dir, socketName)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("socket remains after stop: %v", err)
	}
	startServer(t, dir, testFactory, systemPeerUID)
}

func TestLockPrecedesServiceInitialization(t *testing.T) {
	dir := testState(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := make(chan struct{})
	result := make(chan error, 1)
	go func() {
		result <- Serve(ctx, dir, func(string) (func(control.Request) (control.Response, error), error) {
			close(started)
			<-ctx.Done()
			return testHandle, nil
		})
	}()
	select {
	case <-started:
	case err := <-result:
		t.Fatalf("service setup failed: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("service did not start")
	}
	if err := Serve(context.Background(), dir, func(string) (func(control.Request) (control.Response, error), error) {
		t.Error("second broker initialized during first service setup")
		return nil, nil
	}); err == nil {
		t.Error("second broker acquired the directory during service setup")
	}
	cancel()
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("broker did not stop after service setup")
	}
}

func TestShutdownHoldsDirectoryLock(t *testing.T) {
	dir := testState(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	shuttingDown := make(chan struct{})
	release := make(chan struct{})
	result := make(chan error, 1)
	finished := make(chan struct{})
	t.Cleanup(func() {
		close(release)
		select {
		case <-finished:
		case <-time.After(2 * time.Second):
			t.Error("broker did not finish shutdown")
		}
	})
	go func() {
		defer close(finished)
		result <- ServeWithShutdown(ctx, dir, func(string) (func(control.Request) (control.Response, error), error) {
			cancel()
			return testHandle, nil
		}, func() {
			close(shuttingDown)
			<-release
		})
	}()
	select {
	case <-shuttingDown:
	case err := <-result:
		t.Fatalf("broker exited before shutdown: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("broker did not start shutdown")
	}
	var initialized bool
	err := Serve(context.Background(), dir, func(string) (func(control.Request) (control.Response, error), error) {
		initialized = true
		return nil, errors.New("unexpected service initialization")
	})
	if initialized || err == nil {
		t.Fatalf("second broker acquired the directory during shutdown: %v", err)
	}
}

func TestRunRequestAllowsOnlyGrantID(t *testing.T) {
	want := control.Request{Op: control.OpRun, GrantID: "grant-1"}
	req, err := readRequest(strings.NewReader(`{"op":"run","grant_id":"grant-1"}`))
	if err != nil || req != want {
		t.Fatalf("request = %+v, error = %v", req, err)
	}
}

func TestOverviewRoundTrip(t *testing.T) {
	dir := testState(t)
	request := control.Request{Op: control.OpOverview}
	startServer(t, dir, func(human string) (func(control.Request) (control.Response, error), error) {
		return func(req control.Request) (control.Response, error) {
			if req != request {
				return control.Response{}, fmt.Errorf("unexpected request: %+v", req)
			}
			return control.Response{Overview: &control.Overview{Policy: plan.Policy{Human: human},
				Pending: []plan.Preview{}, Grants: []control.GrantSummary{}, RuntimeEnabled: true}}, nil
		}, nil
	}, systemPeerUID)
	resp, err := Call(context.Background(), dir, request)
	if err != nil || resp.Overview == nil || resp.Overview.Policy.Human != fmt.Sprintf("uid-%d", os.Geteuid()) || !resp.Overview.RuntimeEnabled {
		t.Fatalf("overview response = %+v, error = %v", resp, err)
	}
	if raw := rawCall(t, dir, `{"op":"overview"}`); !strings.Contains(raw, `"Pending":[],"Grants":[],"RuntimeEnabled":true,"More":false`) {
		t.Fatalf("unexpected overview fields: %s", raw)
	}
	if _, err := readResponse(strings.NewReader(`{"response":{"overview":{"extra":true}}}`)); err != errInvalidMessage {
		t.Fatalf("unknown overview response field accepted: %v", err)
	}
}

func TestReadRequestAndHumanOnlyPreview(t *testing.T) {
	want := control.Request{Op: control.OpRead, GrantID: "grant-1"}
	req, err := readRequest(strings.NewReader(`{"op":"read","grant_id":"grant-1"}`))
	if err != nil || req != want {
		t.Fatalf("request = %+v, error = %v", req, err)
	}
	req, err = readRequest(strings.NewReader(`{"op":"preview","repo":"acme/widget","pr":42,"duration":10000,"cap":4,"human_only":true}`))
	if err != nil || !req.HumanOnly {
		t.Fatalf("request = %+v, error = %v", req, err)
	}
}

func TestProfileSocketRoundTrip(t *testing.T) {
	dir := testState(t)
	profile := control.Profile{Name: "daily", HumanOnly: true, Minutes: 2, Cap: 1, Credential: "offline"}
	requests := make(chan control.Request, 3)
	startServer(t, dir, func(string) (func(control.Request) (control.Response, error), error) {
		return func(req control.Request) (control.Response, error) {
			requests <- req
			return control.Response{Overview: &control.Overview{Profiles: []control.Profile{profile}, Credential: "offline"}}, nil
		}, nil
	}, systemPeerUID)
	for _, want := range []control.Request{
		{Op: control.OpCreateProfile, Profile: &profile},
		{Op: control.OpPreview, Repo: "acme/widget", PR: 42, Duration: time.Minute, Cap: 1, HumanOnly: true, ProfileName: profile.Name},
		{Op: control.OpDeleteProfile, ProfileName: profile.Name},
	} {
		reply, err := Call(context.Background(), dir, want)
		if err != nil || reply.Overview == nil || reply.Overview.Credential != "offline" ||
			len(reply.Overview.Profiles) != 1 || reply.Overview.Profiles[0] != profile {
			t.Fatalf("profile response for %q = %+v, error = %v", want.Op, reply, err)
		}
		got := <-requests
		if want.Profile != nil {
			if got.Profile == nil || *got.Profile != *want.Profile {
				t.Fatalf("profile request = %+v, want %+v", got.Profile, want.Profile)
			}
			got.Profile = want.Profile
		}
		if got != want {
			t.Fatalf("request = %+v, want %+v", got, want)
		}
	}
}

func TestInvalidProfileShapes(t *testing.T) {
	for name, data := range map[string]string{
		"unexpected key": `{"Name":"daily","HumanOnly":true,"Checks":false,"Minutes":2,"Cap":1,"Role":"reader"}`,
		"extra key":      `{"Name":"daily","HumanOnly":true,"Checks":false,"Minutes":2,"Cap":1,"Credential":"offline","Role":"reader"}`,
		"duplicate key":  `{"Name":"daily","HumanOnly":true,"Checks":false,"Minutes":2,"Cap":1,"\u0043ap":5,"Credential":"offline"}`,
		"incorrect case": `{"Name":"daily","HumanOnly":true,"checks":false,"Minutes":2,"Cap":1,"Credential":"offline"}`,
		"missing key":    `{"Name":"daily","HumanOnly":true,"Minutes":2,"Cap":1,"Credential":"offline"}`,
		"null boolean":   `{"Name":"daily","HumanOnly":true,"Checks":null,"Minutes":2,"Cap":1,"Credential":"offline"}`,
		"null integer":   `{"Name":"daily","HumanOnly":true,"Checks":false,"Minutes":2,"Cap":null,"Credential":"offline"}`,
		"wrong type":     `{"Name":"daily","HumanOnly":true,"Checks":false,"Minutes":2,"Cap":"1","Credential":"offline"}`,
		"null profile":   `null`,
		"array profile":  `[]`,
	} {
		t.Run(name, func(t *testing.T) {
			request := `{"op":"create_profile","profile":` + data + `}`
			if _, err := readRequest(strings.NewReader(request)); err != errInvalidMessage {
				t.Errorf("malformed profile request: %v", err)
			}
			response := `{"response":{"overview":{"Profiles":[` + data + `]}}}`
			if _, err := readResponse(strings.NewReader(response)); err != errInvalidMessage {
				t.Errorf("malformed overview profile: %v", err)
			}
		})
	}
}

func TestReadAllowsConcurrentRevokeAndDrainsOnShutdown(t *testing.T) {
	dir := testState(t)
	acceptedRead := make(chan struct{})
	jobCtx, cancelJob := context.WithCancel(context.Background())
	drainCtx, releaseRead := context.WithCancel(context.Background())
	defer releaseRead()
	factory := func(string) (func(control.Request) (control.Response, error), error) {
		return func(req control.Request) (control.Response, error) {
			switch req.Op {
			case control.OpRead:
				close(acceptedRead)
				<-jobCtx.Done()
				<-drainCtx.Done()
				return control.Response{}, errors.New("read canceled by shutdown")
			case control.OpRevoke:
				return control.Response{Rejected: 7}, nil
			default:
				return control.Response{}, errors.New("unexpected operation")
			}
		}, nil
	}
	stop := startServerWithShutdown(t, dir, factory, systemPeerUID, cancelJob)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	readErr := make(chan error, 1)
	go func() {
		_, err := Call(ctx, dir, control.Request{Op: control.OpRead, GrantID: "grant-1"})
		readErr <- err
	}()
	select {
	case <-acceptedRead:
	case <-ctx.Done():
		t.Fatal("read did not reach handler")
	}
	resp, err := Call(ctx, dir, control.Request{Op: control.OpRevoke, GrantID: "grant-1"})
	if err != nil || resp.Rejected != 7 {
		t.Fatalf("concurrent revoke = %+v, error = %v", resp, err)
	}
	stopped := make(chan struct{})
	go func() {
		stop()
		close(stopped)
	}()
	select {
	case <-jobCtx.Done():
	case <-ctx.Done():
		t.Fatal("shutdown did not cancel the job before waiting")
	}
	if err := Serve(ctx, dir, func(string) (func(control.Request) (control.Response, error), error) {
		t.Error("second broker acquired state before the request drained")
		return testHandle, nil
	}); err == nil {
		t.Fatal("second broker started while the first broker was draining")
	}
	releaseRead()
	select {
	case <-stopped:
	case <-ctx.Done():
		t.Fatal("broker did not stop after the read drained")
	}
	if err := <-readErr; err == nil {
		t.Fatal("client received a successful reply during shutdown")
	}
}

func rawCall(t *testing.T, dir, data string) string {
	t.Helper()
	conn, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: filepath.Join(dir, socketName), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(conn, data); err != nil {
		t.Fatal(err)
	}
	if err := conn.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	reply, err := io.ReadAll(conn)
	if err != nil {
		t.Fatal(err)
	}
	return string(reply)
}

func TestInvalidRequestsNeverReachHandler(t *testing.T) {
	dir := testState(t)
	var requests atomic.Int32
	startServer(t, dir, func(string) (func(control.Request) (control.Response, error), error) {
		return func(req control.Request) (control.Response, error) {
			requests.Add(1)
			return testHandle(req)
		}, nil
	}, systemPeerUID)
	for name, data := range map[string]string{
		"spoofed human":          `{"op":"reject","version":7,"digest":"digest","human":"uid-0"}`,
		"overview spoofed human": `{"op":"overview","human":"uid-0"}`,
		"overview invalid cap":   `{"op":"overview","cap":0}`,
		"overview invalid mode":  `{"op":"overview","human_only":false}`,
		"overview invalid null":  `{"op":"overview","grant_id":null}`,
		"unknown field":          `{"op":"reject","version":7,"digest":"digest","extra":1}`,
		"wrong operation":        `{"op":"reject","version":7,"digest":"digest","cap":0}`,
		"run with role":          `{"op":"run","grant_id":"grant-1","role":"pr-reader"}`,
		"run without ID":         `{"op":"run"}`,
		"read with role":         `{"op":"read","grant_id":"grant-1","role":"pr-reader"}`,
		"read with repo":         `{"op":"read","grant_id":"grant-1","repo":"acme/widget"}`,
		"read without ID":        `{"op":"read"}`,
		"read with mode":         `{"op":"read","grant_id":"grant-1","human_only":false}`,
		"invalid mode":           `{"op":"preview","repo":"acme/widget","pr":42,"duration":10000,"cap":4,"human_only":"true"}`,
		"empty preview profile":  `{"op":"preview","repo":"acme/widget","pr":42,"duration":10000,"cap":4,"profile_name":""}`,
		"null preview profile":   `{"op":"preview","repo":"acme/widget","pr":42,"duration":10000,"cap":4,"profile_name":null}`,
		"missing preview limits": `{"op":"preview","profile_name":"daily"}`,
		"missing create profile": `{"op":"create_profile"}`,
		"missing delete profile": `{"op":"delete_profile"}`,
		"extra delete arguments": `{"op":"delete_profile","profile_name":"daily","checks":false}`,
		"duplicate key":          `{"op":"reject","version":7,"\u0076ersion":0,"digest":"digest"}`,
		"wrong case":             `{"OP":"reject","version":7,"digest":"digest"}`,
		"missing field":          `{"op":"reject","version":7}`,
		"null field":             `{"op":"reject","version":7,"digest":null}`,
		"trailing object":        `{"op":"reject","version":7,"digest":"digest"}{}`,
		"unknown op":             `{"op":"other","version":7,"digest":"digest"}`,
		"oversize":               strings.Repeat(" ", maxRequestBytes+1),
	} {
		t.Run(name, func(t *testing.T) {
			if got := rawCall(t, dir, data); got != `{"error":"control request failed"}` {
				t.Errorf("malformed request reply = %q", got)
			}
		})
	}
	if got := requests.Load(); got != 0 {
		t.Errorf("handler called %d times on malformed requests", got)
	}
}

func TestPeerUIDMismatchOnBothEnds(t *testing.T) {
	wrongUID := func(*net.UnixConn) (uint32, error) { return uint32(os.Geteuid()) ^ 1, nil }
	t.Run("server", func(t *testing.T) {
		dir := testState(t)
		var requests atomic.Int32
		startServer(t, dir, func(string) (func(control.Request) (control.Response, error), error) {
			return func(req control.Request) (control.Response, error) {
				requests.Add(1)
				return testHandle(req)
			}, nil
		}, wrongUID)
		for _, req := range []control.Request{rejectRequest, {Op: control.OpRead, GrantID: "grant-1"}, {Op: control.OpOverview}} {
			if _, err := Call(context.Background(), dir, req); err == nil {
				t.Errorf("server accepted %q from an unverified client", req.Op)
			}
		}
		if got := requests.Load(); got != 0 {
			t.Errorf("handler called %d times with a mismatched client UID", got)
		}
	})
	t.Run("client", func(t *testing.T) {
		dir := testState(t)
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, socketName)
		listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
		if err != nil {
			t.Fatal(err)
		}
		defer listener.Close()
		if err := os.Chmod(path, 0600); err != nil {
			t.Fatal(err)
		}
		if err := listener.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
			t.Fatal(err)
		}
		if _, err := call(context.Background(), dir, rejectRequest, wrongUID); err == nil {
			t.Error("client accepted an unverified server")
		}
		conn, err := listener.AcceptUnix()
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		if err := conn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
			t.Fatal(err)
		}
		if data, err := io.ReadAll(conn); err != nil || len(data) != 0 {
			t.Fatalf("unverified server received %q, %v", data, err)
		}
	})
}

func TestUnsafeStatePathsArePreserved(t *testing.T) {
	for _, kind := range []string{"open state directory", "linked state directory", "existing file", "linked socket"} {
		t.Run(kind, func(t *testing.T) {
			dir := testState(t)
			file := filepath.Join(filepath.Dir(dir), "keep")
			const contents = "existing contents"
			if err := os.WriteFile(file, []byte(contents), 0600); err != nil {
				t.Fatal(err)
			}
			var err error
			switch kind {
			case "open state directory":
				err = os.Mkdir(dir, 0755)
				if err == nil {
					err = os.Chmod(dir, 0755)
				}
			case "linked state directory":
				private := filepath.Join(filepath.Dir(dir), "private")
				err = os.Mkdir(private, 0700)
				if err == nil {
					err = os.Symlink(private, dir)
				}
			case "existing file":
				err = os.Mkdir(dir, 0700)
				if err == nil {
					file = filepath.Join(dir, socketName)
					err = os.WriteFile(file, []byte(contents), 0600)
				}
			case "linked socket":
				err = os.Mkdir(dir, 0700)
				if err == nil {
					err = os.Symlink(file, filepath.Join(dir, socketName))
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := Serve(context.Background(), dir, func(string) (func(control.Request) (control.Response, error), error) {
				t.Error("service initialized with unsafe socket path")
				return nil, nil
			}); err == nil {
				t.Error("broker accepted an unsafe socket path")
			}
			if _, err := Call(context.Background(), dir, rejectRequest); err == nil {
				t.Error("client accepted an unsafe socket path")
			}
			if data, err := os.ReadFile(file); err != nil || string(data) != contents {
				t.Fatalf("existing file changed: %q, %v", data, err)
			}
		})
	}
}

func TestExistingSocketMustBeStale(t *testing.T) {
	dir := testState(t)
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, socketName)
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	listener.SetUnlinkOnClose(false)
	if err := Serve(context.Background(), dir, func(string) (func(control.Request) (control.Response, error), error) {
		t.Error("service initialized over a live socket")
		return nil, nil
	}); err == nil {
		t.Fatal("broker accepted a live socket")
	}
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); err != nil {
		t.Fatalf("stale socket is missing: %v", err)
	}
	startServer(t, dir, testFactory, systemPeerUID)
	if _, err := Call(context.Background(), dir, rejectRequest); err != nil {
		t.Fatal(err)
	}
}
