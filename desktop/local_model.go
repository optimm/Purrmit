package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/optimm/Purrmit/desktop/internal/localmodel"
)

// ModelStatus describes the app-managed permission assistant.
type ModelStatus struct {
	State   string
	Present bool
	Bytes   int64
	Total   int64
	Error   string
}

const (
	modelIdle        = "idle"
	modelDownloading = "downloading"
	modelImporting   = "importing"
	modelStarting    = "starting"
	modelRunning     = "running"
	modelStopping    = "stopping"
)

var (
	errModelBusy       = errors.New("The local model is busy")
	errModelClosed     = errors.New("The local model is unavailable for this desktop session")
	errModelDialogs    = errors.New("The local model dialog is unavailable")
	errModelDownload   = errors.New("Could not download and verify the local model")
	errModelImport     = errors.New("Could not import and verify the local model")
	errModelVerify     = errors.New("Could not verify the local model. Download or import it again")
	errModelExecutable = errors.New("Choose an installed executable named llama-server")
	errModelPort       = errors.New("Port 18473 is already in use")
	errModelStart      = errors.New("The local model server could not start")
	errModelExited     = errors.New("The local model server stopped unexpectedly")
)

type localModelRuntime struct {
	mu         sync.Mutex
	state      string
	progress   int64
	lastError  string
	operation  *localModelOperation
	serverPath string

	present       func() bool
	verify        func(context.Context) (string, error)
	install       func(context.Context, string, func(int64)) error
	chooseFile    func(title string) (string, error)
	confirm       func(title, message, action string) (bool, error)
	launch        func(context.Context, string, string) (<-chan struct{}, error)
	ready         func(context.Context, <-chan struct{}) error
	portAvailable func() bool
}

type localModelOperation struct {
	ctx      context.Context
	cancel   context.CancelFunc
	done     chan struct{}
	inDialog bool

	chooseFile func(title string) (string, error)
	confirm    func(title, message, action string) (bool, error)
}

func newLocalModelRuntime() localModelRuntime {
	return localModelRuntime{
		state: modelIdle, present: localmodel.Present, verify: localmodel.Verify, install: localmodel.Install,
		launch: launchLocalModel, ready: waitForLocalModelReady, portAvailable: localModelPortAvailable,
	}
}

func (m *localModelRuntime) setDialogs(chooseFile func(string) (string, error), confirm func(string, string, string) (bool, error)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.chooseFile, m.confirm = chooseFile, confirm
}

func (a *App) LocalModelStatus() ModelStatus {
	m := &a.localModel
	m.mu.Lock()
	defer m.mu.Unlock()
	status := ModelStatus{
		State: m.state, Present: m.present(), Bytes: m.progress, Total: localmodel.Size, Error: m.lastError,
	}
	if status.Present && (m.state == modelIdle || m.state == modelStarting || m.state == modelRunning) {
		status.Bytes = status.Total
	}
	return status
}

func (a *App) DownloadLocalModel() error {
	m := &a.localModel
	return m.begin(a.ctx, modelDownloading, func(op *localModelOperation) error {
		approved, err := m.confirmNative(op, "Download the local model", "Purrmit will download a 1.28 GB model file from Hugging Face and verify it before installation.", "Download")
		if err != nil || !approved {
			return err
		}
		return m.installModel(op, "", errModelDownload)
	})
}

func (a *App) ImportLocalModel() error {
	m := &a.localModel
	return m.begin(a.ctx, modelImporting, func(op *localModelOperation) error {
		path, err := m.chooseNative(op, "Choose the Purrmit GGUF model file")
		if err != nil || path == "" {
			return err
		}
		if !filepath.IsAbs(path) {
			return errModelImport
		}
		return m.installModel(op, path, errModelImport)
	})
}

func (a *App) StartLocalModel() error {
	m := &a.localModel
	return m.begin(a.ctx, modelStarting, m.runModel)
}

func (a *App) StopLocalModel() error {
	m := &a.localModel
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.operation != nil {
		m.state = modelStopping
		m.operation.cancel()
	}
	return nil
}

func (m *localModelRuntime) begin(ctx context.Context, state string, run func(*localModelOperation) error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if ctx.Err() != nil {
		return errModelClosed
	}
	if m.operation != nil {
		return errModelBusy
	}
	ctx, cancel := context.WithCancel(ctx)
	op := &localModelOperation{
		ctx: ctx, cancel: cancel, done: make(chan struct{}), chooseFile: m.chooseFile, confirm: m.confirm,
	}
	m.operation, m.state, m.progress, m.lastError = op, state, 0, ""
	go func() {
		err := run(op)
		m.mu.Lock()
		defer m.mu.Unlock()
		if err != nil && op.ctx.Err() == nil {
			m.lastError = err.Error()
		}
		op.cancel()
		m.operation, m.state, m.progress = nil, modelIdle, 0
		close(op.done)
	}()
	return nil
}

func (m *localModelRuntime) waitForCleanup() {
	m.mu.Lock()
	op := m.operation
	// Native Wails dialogs are synchronous and may be waiting for the desktop
	// event loop. Cancellation prevents the operation from continuing after one.
	wait := op != nil && !op.inDialog
	m.mu.Unlock()
	if wait {
		<-op.done
	}
}

func (m *localModelRuntime) installModel(op *localModelOperation, path string, failure error) error {
	if op.ctx.Err() != nil {
		return nil
	}
	if err := m.install(op.ctx, path, func(bytes int64) {
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.operation == op && op.ctx.Err() == nil && bytes > m.progress && bytes <= localmodel.Size {
			m.progress = bytes
		}
	}); err != nil {
		return failure
	}
	return nil
}

func (m *localModelRuntime) runModel(op *localModelOperation) error {
	if !m.present() {
		return errModelVerify
	}
	binary, expected, err := m.serverExecutable(op)
	if err != nil || binary == "" {
		return err
	}
	approved, err := m.confirmNative(op, "Start the local model", "Purrmit will run this trusted llama.cpp server on this Mac:\n\n"+binary, "Start")
	if err != nil || !approved || op.ctx.Err() != nil {
		return err
	}
	m.serverPath = binary
	model, err := m.verify(op.ctx)
	if err != nil || !filepath.IsAbs(model) {
		return errModelVerify
	}
	if op.ctx.Err() != nil {
		return nil
	}
	if !m.portAvailable() {
		return errModelPort
	}
	actual, info, err := localModelExecutable(binary)
	if err != nil || actual != binary || !os.SameFile(info, expected) {
		return errModelExecutable
	}
	processCtx, cancel := context.WithCancel(op.ctx)
	defer cancel()
	exited, err := m.launch(processCtx, binary, model)
	if err != nil {
		return errModelStart
	}
	defer func() {
		cancel()
		<-exited
	}()
	if err := m.ready(op.ctx, exited); err != nil {
		return errModelStart
	}
	m.mu.Lock()
	if op.ctx.Err() == nil {
		m.state = modelRunning
	}
	m.mu.Unlock()
	select {
	case <-op.ctx.Done():
		return nil
	case <-exited:
		return errModelExited
	}
}

func (m *localModelRuntime) serverExecutable(op *localModelOperation) (string, os.FileInfo, error) {
	for _, path := range []string{m.serverPath, "/opt/homebrew/bin/llama-server", "/usr/local/bin/llama-server"} {
		if resolved, info, err := localModelExecutable(path); err == nil {
			return resolved, info, nil
		}
	}
	path, err := m.chooseNative(op, "Choose the installed llama-server executable")
	if err != nil || path == "" {
		return "", nil, err
	}
	return localModelExecutable(path)
}

func localModelExecutable(path string) (string, os.FileInfo, error) {
	if !filepath.IsAbs(path) || filepath.Base(path) != "llama-server" {
		return "", nil, errModelExecutable
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || filepath.Base(resolved) != "llama-server" || !utf8.ValidString(resolved) || strings.IndexFunc(resolved, func(r rune) bool {
		return unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp)
	}) >= 0 {
		return "", nil, errModelExecutable
	}
	info, err := os.Lstat(resolved)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return "", nil, errModelExecutable
	}
	return resolved, info, nil
}

func (m *localModelRuntime) chooseNative(op *localModelOperation, title string) (string, error) {
	if op.chooseFile == nil {
		return "", errModelDialogs
	}
	var path string
	err := m.withDialog(op, func() error {
		var err error
		path, err = op.chooseFile(title)
		return err
	})
	return path, err
}

func (m *localModelRuntime) confirmNative(op *localModelOperation, title, message, action string) (bool, error) {
	if op.confirm == nil {
		return false, errModelDialogs
	}
	var approved bool
	err := m.withDialog(op, func() error {
		var err error
		approved, err = op.confirm(title, message, action)
		return err
	})
	return approved, err
}

func (m *localModelRuntime) withDialog(op *localModelOperation, show func() error) error {
	m.mu.Lock()
	if op.ctx.Err() != nil {
		m.mu.Unlock()
		return op.ctx.Err()
	}
	op.inDialog = true
	m.mu.Unlock()
	err := show()
	m.mu.Lock()
	op.inDialog = false
	m.mu.Unlock()
	if err != nil {
		return errModelDialogs
	}
	return op.ctx.Err()
}
