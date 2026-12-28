package main

import (
	"context"
	"testing"
	"time"
)

func TestApprovalMonitorTracksPendingAcrossReconnect(t *testing.T) {
	var state approvalMonitorState
	for _, step := range []struct {
		name            string
		status          approvalStatus
		changed, notify bool
	}{
		{name: "initially disconnected"},
		{name: "baseline", status: approvalStatus{true, 10, 20}, changed: true},
		{name: "unchanged", status: approvalStatus{true, 10, 20}},
		{name: "new versions in full window", status: approvalStatus{true, 10, 22}, notify: true},
		{name: "older approvals surface", status: approvalStatus{true, 8, 19}, changed: true},
		{name: "disconnected", changed: true},
		{name: "reconnected to same approvals", status: approvalStatus{true, 8, 19}, changed: true},
		{name: "queue clears", status: approvalStatus{connected: true}, changed: true},
		{name: "new approval", status: approvalStatus{true, 1, 25}, changed: true, notify: true},
		{name: "disconnected again", changed: true},
		{name: "reconnected to new approvals", status: approvalStatus{true, 4, 28}, changed: true, notify: true},
	} {
		changed, notify := state.observe(step.status)
		if changed != step.changed || notify != step.notify {
			t.Errorf("%s: got changed=%v notify=%v, want changed=%v notify=%v", step.name, changed, notify, step.changed, step.notify)
		}
	}
}

func TestApprovalMonitorCancelsActivePollWithoutPublishing(t *testing.T) {
	deadline, end := context.WithTimeout(context.Background(), time.Second)
	defer end()
	started := make(chan context.Context, 1)
	updates := make(chan struct{}, 1)
	stop := startApprovalMonitor(deadline, func(ctx context.Context) (approvalStatus, bool) {
		started <- ctx
		<-ctx.Done()
		return approvalStatus{connected: true, count: 1, newestVersion: 1}, true
	}, func(bool, int) {
		updates <- struct{}{}
	}, func() {
		updates <- struct{}{}
	})
	select {
	case ctx := <-started:
		if ctx.Err() != nil {
			t.Fatal("monitor started with a canceled poll")
		}
	case <-deadline.Done():
		t.Fatal("monitor did not start its initial poll")
	}
	stop()
	select {
	case <-updates:
		t.Fatal("monitor published an update after canceling its active poll")
	default:
	}
}

func TestApprovalMonitorDoesNotOverlapPolls(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	ticks := make(chan time.Time, 1)
	started := make(chan struct{})
	finish := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		watchApprovals(ctx, ticks, func(poll context.Context) (approvalStatus, bool) {
			select {
			case started <- struct{}{}:
			case <-poll.Done():
			}
			select {
			case <-finish:
			case <-poll.Done():
			}
			return approvalStatus{}, false
		}, func(bool, int) {}, func() {})
	}()
	waitForPoll := func() {
		t.Helper()
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal("monitor did not start polling")
		}
	}
	waitForPoll()
	ticks <- time.Now()
	select {
	case <-started:
		t.Fatal("another poll started before the active poll completed")
	case <-time.After(10 * time.Millisecond):
	}
	finish <- struct{}{}
	waitForPoll()
	cancel()
	<-done
}
