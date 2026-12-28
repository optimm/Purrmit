//go:build cgo && ((darwin && !ios) || (linux && !android))

package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"agent-security/internal/plan"
)

func defaultTestApp(t *testing.T) *App {
	t.Helper()
	// Darwin limits the length of Unix socket paths.
	home, err := os.MkdirTemp("/tmp", "as-desk-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	app := newApp(filepath.Join(home, ".agent-security"), true)
	t.Cleanup(app.close)
	return app
}

func TestDesktopOfflineWorkspaceRelaunch(t *testing.T) {
	app := defaultTestApp(t)
	if _, err := app.Overview(); err != errBrokerUnavailable || !app.SetupAvailable() || app.ManagedOffline() {
		t.Fatalf("fresh desktop has unexpected setup status: %v", err)
	}
	for _, path := range []string{app.state, app.offline} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("discovery touched %s: %v", path, err)
		}
	}
	if err := os.Mkdir(app.state, 0700); err != nil {
		t.Fatal(err)
	}
	if !app.SetupAvailable() {
		t.Fatal("a default state directory with no broker hid setup")
	}
	data, err := app.StartOffline()
	started := decodeResponse(t, data, err)
	if started.Overview == nil || started.Overview.Policy.Resource != (plan.Resource{Repo: "acme/widget", PR: 42}) ||
		started.Overview.RuntimeEnabled || started.GitHubApp != nil || !app.ManagedOffline() || app.SetupAvailable() {
		t.Fatalf("unexpected desktop workspace: %s", data)
	}
	if _, err := app.StartOffline(); err != errSetupUnavailable {
		t.Fatalf("a second setup returned %v", err)
	}
	data, err = app.Preview(true, true, 5, 4)
	preview := decodeResponse(t, data, err).Preview
	data, err = app.Approve(preview.Version, preview.Digest)
	grant := decodeResponse(t, data, err).Receipt.RootGrantID
	data, err = app.Read(grant)
	if read := decodeResponse(t, data, err).Read; read == nil || read.PR == nil || len(read.Checks) == 0 {
		t.Fatalf("offline fixture did not return a PR and checks: %s", data)
	}
	busy := newApp(app.state, true)
	t.Cleanup(busy.close)
	if _, err := busy.Overview(); err != errOfflineUnavailable || busy.ManagedOffline() || busy.SetupAvailable() {
		t.Fatalf("second instance took over the workspace: %v", err)
	}
	app.close()
	if !app.owned.stopped() {
		t.Fatal("close returned before the broker stopped")
	}
	if _, err := os.Lstat(filepath.Join(app.offline, "ctl.sock")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("offline socket remained after shutdown: %v", err)
	}
	if entries, err := os.ReadDir(app.state); err != nil || len(entries) != 0 {
		t.Fatalf("desktop setup touched the default broker state: %v, %v", entries, err)
	}
	reopened := newApp(app.state, true)
	t.Cleanup(reopened.close)
	if reopened.SetupAvailable() || reopened.ManagedOffline() || reopened.selected != "" {
		t.Fatal("setup availability selected a workspace on relaunch")
	}
	data, err = reopened.Overview()
	overview := decodeResponse(t, data, err).Overview
	if overview == nil || len(overview.Grants) != 1 || overview.Grants[0].Receipt.RootGrantID != grant || !reopened.ManagedOffline() {
		t.Fatalf("relaunch did not resume the desktop grant history: %s", data)
	}
}

func TestDesktopPrefersDefaultBrokerAndKeepsSelection(t *testing.T) {
	app := defaultTestApp(t)
	if !app.SetupAvailable() {
		t.Fatal("expected setup on first launch")
	}
	resource := plan.Resource{Repo: "acme/another", PR: 123}
	stop := serveOfflineBroker(t, app.state, resource)
	if app.SetupAvailable() || app.selected != "" {
		t.Fatal("setup availability selected the newly started default broker")
	}
	if _, err := app.StartOffline(); err != errDefaultAppeared {
		t.Fatalf("offline setup proceeded after the default broker appeared: %v", err)
	}
	if _, err := os.Lstat(app.offline); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("setup created offline state despite the default broker: %v", err)
	}
	data, err := app.Overview()
	if got := decodeResponse(t, data, err).Overview.Policy.Resource; got != resource || app.ManagedOffline() || app.SetupAvailable() {
		t.Fatalf("did not attach to the default broker: %s", data)
	}
	stop()
	offline := newApp(app.state, true)
	t.Cleanup(offline.close)
	data, err = offline.StartOffline()
	decodeResponse(t, data, err)
	if _, err := app.Overview(); err != errBrokerUnavailable || app.ManagedOffline() || app.SetupAvailable() {
		t.Fatalf("desktop switched to an offline workspace after disconnect: %v", err)
	}
	serveOfflineBroker(t, app.state, resource)
	if data, err := offline.Overview(); decodeResponse(t, data, err).Overview.Policy.Resource == resource || !offline.ManagedOffline() {
		t.Fatalf("offline desktop switched to a newly started default broker: %s", data)
	}
	// A new process with an existing desktop workspace still prefers the default broker.
	reopened := newApp(app.state, true)
	t.Cleanup(reopened.close)
	data, err = reopened.Overview()
	if got := decodeResponse(t, data, err).Overview.Policy.Resource; got != resource || reopened.ManagedOffline() {
		t.Fatalf("relaunch preferred desktop state over the default broker: %s", data)
	}
}

func TestDesktopExplicitAndUnrecognizedState(t *testing.T) {
	app := defaultTestApp(t)
	explicit := newApp(app.state, false)
	t.Cleanup(explicit.close)
	if _, err := explicit.StartOffline(); err != errSetupUnavailable || explicit.SetupAvailable() || explicit.ManagedOffline() {
		t.Fatalf("explicit state exposed offline setup: %v", err)
	}
	if err := os.Mkdir(app.offline, 0700); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(app.offline, "existing")
	if err := os.WriteFile(sentinel, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Overview(); err != errOfflineUnavailable || app.SetupAvailable() {
		t.Fatalf("unrecognized workspace accepted: %v", err)
	}
	if _, err := app.StartOffline(); err != errOfflineUnavailable {
		t.Fatalf("setup accepted an existing workspace: %v", err)
	}
	if entries, err := os.ReadDir(app.offline); err != nil || len(entries) != 1 || entries[0].Name() != "existing" {
		t.Fatalf("existing workspace was modified: %v, %v", entries, err)
	}
}
