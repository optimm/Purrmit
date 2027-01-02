//go:build cgo && ((darwin && !ios) || (linux && !android))

package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/optimm/Purrmit/internal/control"
	"github.com/optimm/Purrmit/internal/plan"
	"github.com/optimm/Purrmit/internal/transport"
)

func TestOfflineBrokerRoundTrip(t *testing.T) {
	resource := plan.Resource{Repo: "acme/widget", PR: 42}
	app := startOfflineBroker(t, resource)

	data, err := app.Overview()
	overview := decodeResponse(t, data, err).Overview
	if overview == nil || overview.Policy.Resource != resource || overview.RuntimeEnabled {
		t.Fatalf("unexpected broker overview: %+v", overview)
	}

	if _, err := app.Preview(true, true, 60, 4); err != errInvalidPreview {
		t.Fatalf("invalid duration returned %v", err)
	}

	data, err = app.Preview(true, true, 5, 4)
	preview := decodeResponse(t, data, err).Preview
	if preview == nil || preview.Plan.Resource != resource || preview.Plan.Cap != 4 ||
		preview.Plan.Duration != 5*time.Minute || len(preview.Plan.Actions) != 2 || !plan.IsHumanOnly(preview.Plan) {
		t.Fatalf("unexpected preview: %+v", preview)
	}

	if _, err := app.Approve(preview.Version, "invalid"); err == nil || control.ErrorFromPublic(err.Error()) != err {
		t.Fatalf("unexpected invalid approval error: %v", err)
	}

	data, err = app.Reject(preview.Version, preview.Digest)
	if rejected := decodeResponse(t, data, err).Rejected; rejected != preview.Version {
		t.Fatalf("unexpected rejected version: %d", rejected)
	}

	data, err = app.Preview(true, true, 5, 4)
	preview = decodeResponse(t, data, err).Preview
	if preview == nil {
		t.Fatal("no preview after rejection")
	}

	data, err = app.Approve(preview.Version, preview.Digest)
	receipt := decodeResponse(t, data, err).Receipt
	if receipt == nil || receipt.RootGrantID == "" || receipt.Resource != resource {
		t.Fatalf("unexpected approval receipt: %+v", receipt)
	}

	if _, err := app.Run(receipt.RootGrantID); err == nil || err.Error() != "runtime is unavailable" {
		t.Fatalf("unexpected disabled runtime result: %v", err)
	}

	data, err = app.Read(receipt.RootGrantID)
	result := decodeResponse(t, data, err)
	if result.Read == nil || result.Read.PR == nil || len(result.Read.Checks) == 0 ||
		result.Receipt == nil || result.Receipt.Used < 2 {
		t.Fatalf("unexpected read response: %s", data)
	}

	data, err = app.Revoke(receipt.RootGrantID)
	revoked := decodeResponse(t, data, err).Receipt
	if revoked == nil || revoked.EndReason != "revoked" {
		t.Fatalf("unexpected revoke receipt: %+v", revoked)
	}
}

func startOfflineBroker(t *testing.T, resource plan.Resource) *App {
	t.Helper()
	// Keep the temporary Unix socket path within the macOS length limit.
	parent, err := os.MkdirTemp("/tmp", "as-desk-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(parent) })
	dir := filepath.Join(parent, "state")
	serveOfflineBroker(t, dir, resource)
	app := newApp(dir, false)
	t.Cleanup(app.close)
	return app
}

func serveOfflineBroker(t *testing.T, dir string, resource plan.Resource) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	var serveErr error
	var service *control.Service
	go func() {
		defer close(done)
		serveErr = transport.ServeWithShutdown(ctx, dir, func(human string) (func(control.Request) (control.Response, error), error) {
			var err error
			service, err = control.New(dir, human, resource, time.Now)
			if err != nil {
				return nil, err
			}
			if err := service.EnableHumanReads(ctx); err != nil {
				return nil, err
			}
			return service.Handle, nil
		}, func() {
			if service != nil {
				service.Wait()
			}
		})
	}()
	stop := func() {
		cancel()
		select {
		case <-done:
			if serveErr != nil {
				t.Errorf("stop offline broker: %v", serveErr)
			}
		case <-time.After(2 * time.Second):
			t.Error("offline broker did not stop")
		}
	}
	t.Cleanup(stop)
	timeout := time.NewTimer(2 * time.Second)
	defer timeout.Stop()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		info, err := os.Lstat(filepath.Join(dir, "ctl.sock"))
		if err == nil && info.Mode() == os.ModeSocket|0600 {
			return stop
		}
		select {
		case <-done:
			t.Fatalf("offline broker stopped before it was ready: %v", serveErr)
		case <-timeout.C:
			t.Fatal("offline broker did not start")
		case <-ticker.C:
		}
	}
}
