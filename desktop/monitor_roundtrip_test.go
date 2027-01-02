//go:build cgo && ((darwin && !ios) || (linux && !android))

package main

import (
	"context"
	"testing"
	"time"

	"github.com/optimm/Purrmit/internal/plan"
)

func TestApprovalMonitorOnlyPollsSelectedWorkspace(t *testing.T) {
	broker := startOfflineBroker(t, plan.Resource{Repo: "acme/widget", PR: 42})
	app := newApp(broker.state, true)
	t.Cleanup(app.close)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	data, err := broker.Preview(false, true, 5, 1)
	first := decodeResponse(t, data, err).Preview
	data, err = broker.Preview(false, true, 5, 1)
	second := decodeResponse(t, data, err).Preview
	if first == nil || second == nil || first.Version >= second.Version {
		t.Fatal("could not create ordered test previews")
	}
	if status, sampled := app.selectedApprovalStatus(ctx); !sampled || status != (approvalStatus{}) {
		t.Fatalf("monitor discovered an unselected broker: %+v", status)
	}
	if app.selected != "" || app.owned != nil {
		t.Fatal("monitor changed the workspace selection")
	}
	if _, err := app.Overview(); err != nil {
		t.Fatal(err)
	}
	want := approvalStatus{connected: true, count: 2, newestVersion: second.Version}
	if status, sampled := app.selectedApprovalStatus(ctx); !sampled || status != want {
		t.Fatalf("monitor status = %+v, want %+v", status, want)
	}
}
