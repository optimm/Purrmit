package main

import (
	"context"
	"time"

	"github.com/optimm/Purrmit/internal/control"
	"github.com/optimm/Purrmit/internal/transport"
)

const (
	approvalPollInterval = 4 * time.Second
	approvalPollTimeout  = 2 * time.Second
)

type approvalStatus struct {
	connected     bool
	count         int
	newestVersion int
}

type approvalMonitorState struct {
	connected bool
	count     int
	observed  bool
	highWater int
}

func (s *approvalMonitorState) observe(status approvalStatus) (changed, notify bool) {
	changed = s.connected != status.connected || s.count != status.count
	s.connected, s.count = status.connected, status.count
	if status.connected {
		// Versions increase within the selected workspace. Keep the largest one
		// seen even when the broker disconnects or older reviews move into view.
		notify = s.observed && status.newestVersion > s.highWater
		s.highWater = max(s.highWater, status.newestVersion)
		s.observed = true
	}
	return changed, notify
}

func startApprovalMonitor(parent context.Context, fetch func(context.Context) (approvalStatus, bool), update func(bool, int), notify func()) func() {
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(approvalPollInterval)
		defer ticker.Stop()
		watchApprovals(ctx, ticker.C, fetch, update, notify)
	}()
	return func() {
		cancel()
		<-done
	}
}

func watchApprovals(ctx context.Context, ticks <-chan time.Time, fetch func(context.Context) (approvalStatus, bool), update func(bool, int), notify func()) {
	var state approvalMonitorState
	for ctx.Err() == nil {
		pollCtx, cancel := context.WithTimeout(ctx, approvalPollTimeout)
		status, sampled := fetch(pollCtx)
		cancel()
		if ctx.Err() != nil {
			return
		}
		if sampled {
			changed, newApproval := state.observe(status)
			if changed {
				update(status.connected, status.count)
			}
			if newApproval {
				notify()
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticks:
		}
	}
}

func (a *App) selectedApprovalStatus(ctx context.Context) (approvalStatus, bool) {
	// Foreground discovery and offline setup can hold this lock while reaching
	// the broker. Skip this poll instead of waiting on or starting either one.
	if !a.mu.TryLock() {
		return approvalStatus{}, false
	}
	state, owned := a.selected, a.owned
	a.mu.Unlock()
	if state == "" || owned.stopped() {
		return approvalStatus{}, true
	}
	resp, err := transport.Call(ctx, state, control.Request{Op: control.OpOverview})
	if err != nil || resp.Overview == nil || owned.stopped() {
		return approvalStatus{}, true
	}
	pending := resp.Overview.Pending
	status := approvalStatus{connected: true, count: len(pending)}
	if len(pending) != 0 {
		status.newestVersion = pending[0].Version
	}
	return status, true
}
