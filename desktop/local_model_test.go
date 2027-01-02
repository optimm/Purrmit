package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/optimm/Purrmit/desktop/internal/localmodel"
)

func TestLocalModelDownloadRequiresConfirmation(t *testing.T) {
	app := newApp(t.TempDir(), false)
	defer app.close()
	app.localModel.confirm = func(_, message, action string) (bool, error) {
		if !strings.Contains(message, "1.28 GB") || !strings.Contains(message, "Hugging Face") || action != "Download" {
			t.Errorf("unexpected download dialog: %q, %q", message, action)
		}
		return false, nil
	}
	app.localModel.install = func(context.Context, string, func(int64)) error {
		t.Error("started download after declining")
		return nil
	}
	if err := app.DownloadLocalModel(); err != nil {
		t.Fatal(err)
	}
	status := waitModelState(t, app, modelIdle)
	if status.Error != "" || status.Total != localmodel.Size {
		t.Fatalf("unexpected status: %+v", status)
	}
}

func TestLocalModelImportProgressAndCancel(t *testing.T) {
	app := newApp(t.TempDir(), false)
	defer app.close()
	selected := filepath.Join(t.TempDir(), "model.gguf")
	app.localModel.chooseFile = func(string) (string, error) { return selected, nil }
	app.localModel.present = func() bool { return false }
	installed := make(chan string, 1)
	app.localModel.install = func(ctx context.Context, source string, progress func(int64)) error {
		progress(512)
		progress(256)
		progress(localmodel.Size + 1)
		installed <- source
		<-ctx.Done()
		return ctx.Err()
	}
	if err := app.ImportLocalModel(); err != nil {
		t.Fatal(err)
	}
	select {
	case source := <-installed:
		if source != selected {
			t.Fatalf("unexpected source: %q", source)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("import did not start")
	}
	if got := app.LocalModelStatus(); got.State != modelImporting || got.Bytes != 512 || got.Present || got.Error != "" {
		t.Fatalf("unexpected status: %+v", got)
	}
	if err := app.DownloadLocalModel(); !errors.Is(err, errModelBusy) {
		t.Fatalf("download during import: %v", err)
	}
	if err := app.StopLocalModel(); err != nil {
		t.Fatal(err)
	}
	if got := waitModelState(t, app, modelIdle); got.Error != "" || got.Bytes != 0 {
		t.Fatalf("unexpected status after cancellation: %+v", got)
	}
}

func TestLocalModelCloseDuringNativeDialog(t *testing.T) {
	app := newApp(t.TempDir(), false)
	opening, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	app.localModel.confirm = func(string, string, string) (bool, error) {
		close(opening)
		<-release
		return true, nil
	}
	app.localModel.install = func(context.Context, string, func(int64)) error {
		t.Error("started download after shutdown")
		return nil
	}
	if err := app.DownloadLocalModel(); err != nil {
		t.Fatal(err)
	}
	awaitLocalModelSignal(t, opening)
	closed := make(chan struct{})
	go func() {
		app.close()
		close(closed)
	}()
	awaitLocalModelSignal(t, closed)
	if err := app.StartLocalModel(); !errors.Is(err, errModelClosed) {
		t.Fatalf("start after shutdown: %v", err)
	}
	// The native dialog still owns the operation until it returns. Release it
	// and wait for cancellation to be observed before returning from the test.
	release <- struct{}{}
	waitModelState(t, app, modelIdle)
}

func TestLocalModelVerifyAndPortPrecedeLaunch(t *testing.T) {
	for _, test := range []struct {
		name, failure string
		verifyError   error
		portChecked   bool
	}{
		{"invalid model", errModelVerify.Error(), errors.New("private model path"), false},
		{"port occupied", errModelPort.Error(), nil, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			app, _ := configureLocalModelStart(t)
			defer app.close()
			checked := false
			app.localModel.verify = func(context.Context) (string, error) { return "/verified.gguf", test.verifyError }
			app.localModel.portAvailable = func() bool {
				checked = true
				return false
			}
			app.localModel.launch = func(context.Context, string, string) (<-chan struct{}, error) {
				t.Error("launched despite failed preflight")
				return nil, errors.New("unexpected launch")
			}
			if err := app.StartLocalModel(); err != nil {
				t.Fatal(err)
			}
			if status := waitModelState(t, app, modelIdle); status.Error != test.failure || checked != test.portChecked {
				t.Fatalf("status %+v, port checked %t", status, checked)
			}
		})
	}
}

func TestLocalModelReapsOwnedProcess(t *testing.T) {
	for _, test := range []struct {
		name         string
		startupFails bool
		shutdown     bool
	}{
		{name: "stop"}, {name: "shutdown", shutdown: true}, {name: "startup failure", startupFails: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			app, server := configureLocalModelStart(t)
			defer app.close()
			exited := make(chan struct{})
			app.localModel.launch = func(ctx context.Context, binary, model string) (<-chan struct{}, error) {
				if binary != server || model != "/verified.gguf" {
					t.Errorf("unexpected binary or model: %q %q", binary, model)
				}
				go func() {
					<-ctx.Done()
					close(exited)
				}()
				return exited, nil
			}
			app.localModel.ready = func(context.Context, <-chan struct{}) error {
				if test.startupFails {
					return errors.New("private process output")
				}
				return nil
			}
			if err := app.StartLocalModel(); err != nil {
				t.Fatal(err)
			}
			if test.startupFails {
				if status := waitModelState(t, app, modelIdle); status.Error != errModelStart.Error() {
					t.Fatalf("unexpected error: %q", status.Error)
				}
			} else {
				waitModelState(t, app, modelRunning)
				if test.shutdown {
					app.close()
				} else if err := app.StopLocalModel(); err != nil {
					t.Fatal(err)
				}
				if status := waitModelState(t, app, modelIdle); status.Error != "" {
					t.Fatalf("unexpected error: %q", status.Error)
				}
			}
			awaitLocalModelSignal(t, exited)
		})
	}
}

func TestLocalModelCommandIsFixed(t *testing.T) {
	t.Setenv("HF_TOKEN", "private")
	cmd := localModelCommand(context.Background(), "/trusted/llama-server", "/a model.gguf")
	want := []string{"/trusted/llama-server", "-m", "/a model.gguf",
		"--host", "127.0.0.1", "--port", "18473", "--offline", "--no-webui", "--no-mmproj",
		"-c", "2048", "-t", "2", "-tb", "2", "-np", "1", "-ngl", "auto", "--threads-http", "2",
		"--cache-ram", "0", "--reasoning", "off", "--jinja"}
	if !slices.Equal(cmd.Args, want) || !slices.Equal(cmd.Env, []string{"PATH=/usr/bin:/bin"}) || cmd.Dir != "/" ||
		cmd.Stdout != nil || cmd.Stderr != nil || cmd.Stdin != nil {
		t.Fatal("unexpected server command configuration")
	}
}

func TestLocalModelHealthCheck(t *testing.T) {
	for _, test := range []struct {
		status int
		body   string
		want   bool
	}{
		{http.StatusOK, `{"status":"ok"}`, true},
		{http.StatusOK, `{"status":"loading"}`, false},
		{http.StatusOK, `{"status":"ok"}` + strings.Repeat(" ", 1024), false},
		{http.StatusOK, `{"status":"ok"}{}`, false},
		{http.StatusServiceUnavailable, `{"status":"ok"}`, false},
		{http.StatusFound, `{"status":"ok"}`, false},
	} {
		client := &http.Client{
			CheckRedirect: localModelHealthClient.CheckRedirect,
			Transport: localModelHealthTransport(func(req *http.Request) (*http.Response, error) {
				if req.URL.String() != "http://127.0.0.1:18473/health" || req.Method != http.MethodGet {
					t.Fatalf("unexpected health request: %s %s", req.Method, req.URL)
				}
				return &http.Response{
					StatusCode: test.status, Body: io.NopCloser(strings.NewReader(test.body)),
					Header: http.Header{"Location": []string{"https://example.com"}},
				}, nil
			}),
		}
		if got := localModelHealthy(context.Background(), client); got != test.want {
			t.Errorf("status %d, response body length %d: got %t", test.status, len(test.body), got)
		}
	}
	if localModelHealthClient.Transport.(*http.Transport).Proxy != nil || localModelHealthClient.Timeout <= 0 {
		t.Fatal("unexpected health transport configuration")
	}
}

type localModelHealthTransport func(*http.Request) (*http.Response, error)

func (f localModelHealthTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func configureLocalModelStart(t *testing.T) (*App, string) {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	server := filepath.Join(dir, "llama-server")
	if err := os.WriteFile(server, nil, 0700); err != nil {
		t.Fatal(err)
	}
	app := newApp(t.TempDir(), false)
	app.localModel.present = func() bool { return true }
	app.localModel.verify = func(context.Context) (string, error) { return "/verified.gguf", nil }
	app.localModel.portAvailable = func() bool { return true }
	app.localModel.serverPath = server
	app.localModel.confirm = func(_, message, action string) (bool, error) {
		if !strings.HasSuffix(message, server) || action != "Start" {
			t.Errorf("unexpected start dialog: %q, %q", message, action)
		}
		return true, nil
	}
	return app, server
}

func waitModelState(t *testing.T, app *App, state string) ModelStatus {
	t.Helper()
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		status := app.LocalModelStatus()
		if status.State == state {
			return status
		}
		select {
		case <-deadline.C:
			t.Fatalf("wanted state %q, last status %+v", state, status)
		case <-ticker.C:
		}
	}
}

func awaitLocalModelSignal(t *testing.T, signal <-chan struct{}) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for local model")
	}
}
