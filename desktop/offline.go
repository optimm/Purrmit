package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/optimm/Purrmit/internal/control"
	"github.com/optimm/Purrmit/internal/plan"
	"github.com/optimm/Purrmit/internal/transport"
)

const (
	offlineMarker         = ".desktop-offline"
	offlineStartupTimeout = 5 * time.Second
)

var (
	errOfflineUnavailable = errors.New("could not open the desktop offline workspace. It may be in use or its state may be unavailable")
	errSetupUnavailable   = errors.New("offline setup is unavailable for this desktop session")
	errDefaultAppeared    = errors.New("the default broker is available. Refresh to connect to it")
	errDefaultUncertain   = errors.New("could not verify the default broker is disconnected")
)

type offlineBroker struct {
	done chan struct{}
}

func (b *offlineBroker) stopped() bool {
	if b == nil {
		return false
	}
	select {
	case <-b.done:
		return true
	default:
		return false
	}
}

func (a *App) SetupAvailable() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.offline == "" || a.selected != "" || a.ctx.Err() != nil {
		return false
	}
	if _, err := os.Lstat(a.offline); !errors.Is(err, os.ErrNotExist) {
		return false
	}
	_, err := transport.Call(a.ctx, a.state, control.Request{Op: control.OpOverview})
	return brokerDisconnected(err) && a.ctx.Err() == nil
}

func (a *App) ManagedOffline() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.owned != nil
}

func (a *App) StartOffline() (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.offline == "" || a.selected != "" || a.ctx.Err() != nil {
		return "", errSetupUnavailable
	}
	_, err := transport.Call(a.ctx, a.state, control.Request{Op: control.OpOverview})
	if err == nil || control.ErrorFromPublic(err.Error()) == err {
		return "", errDefaultAppeared
	}
	if !brokerDisconnected(err) {
		return "", errDefaultUncertain
	}
	if err := os.Mkdir(a.offline, 0700); err != nil {
		return "", errOfflineUnavailable
	}
	info, err := os.Lstat(a.offline)
	if err != nil || info.Mode() != os.ModeDir|0700 {
		return "", errOfflineUnavailable
	}
	return displayResponse(a.startOffline(info, true))
}

// discover runs with a.mu held, before the desktop has selected a workspace.
func (a *App) discover() (control.Response, error) {
	if a.ctx.Err() != nil {
		return control.Response{}, errBrokerUnavailable
	}
	resp, err := transport.Call(a.ctx, a.state, control.Request{Op: control.OpOverview})
	if err == nil || control.ErrorFromPublic(err.Error()) == err {
		a.selected = a.state
		return publicResponse(resp, err)
	}
	if !brokerDisconnected(err) {
		return control.Response{}, errDefaultUncertain
	}
	info, err := os.Lstat(a.offline)
	if errors.Is(err, os.ErrNotExist) {
		return control.Response{}, errBrokerUnavailable
	}
	if err != nil || !resumableOffline(a.offline, info) {
		return control.Response{}, errOfflineUnavailable
	}
	return a.startOffline(info, false)
}

func brokerDisconnected(err error) bool {
	return errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED)
}

func resumableOffline(dir string, info os.FileInfo) bool {
	if info.Mode() != os.ModeDir|0700 {
		return false
	}
	marker, err := os.Lstat(filepath.Join(dir, offlineMarker))
	if err != nil || marker.Mode() != 0600 || marker.Size() != 0 {
		return false
	}
	// The control service validates the history. Require its presence so a
	// previously initialized workspace cannot silently reset to empty history.
	_, err = os.Lstat(filepath.Join(dir, "control-state.json"))
	return err == nil
}

func (a *App) startOffline(expected os.FileInfo, fresh bool) (control.Response, error) {
	state := a.offline
	resource := plan.Resource{Repo: "acme/widget", PR: 42}
	ctx, cancel := context.WithCancel(a.ctx)
	b := &offlineBroker{done: make(chan struct{})}
	initialized := make(chan struct{})
	go func() {
		defer close(b.done)
		var service *control.Service
		_ = transport.ServeWithShutdown(ctx, state, func(human string) (func(control.Request) (control.Response, error), error) {
			info, err := os.Lstat(state)
			if err != nil || !os.SameFile(expected, info) || info.Mode() != expected.Mode() {
				return nil, errOfflineUnavailable
			}
			if fresh {
				entries, err := os.ReadDir(state)
				if err != nil || len(entries) != 0 {
					return nil, errOfflineUnavailable
				}
			} else if !resumableOffline(state, info) {
				return nil, errOfflineUnavailable
			}
			service, err = control.New(state, human, resource, time.Now)
			if err != nil {
				return nil, err
			}
			if err := service.EnableHumanReads(ctx); err != nil {
				return nil, err
			}
			if fresh {
				if err := markOffline(state); err != nil {
					return nil, err
				}
			}
			close(initialized)
			return service.Handle, nil
		}, func() {
			cancel()
			if service != nil {
				service.Wait()
			}
		})
		cancel()
	}()
	startup, stop := context.WithTimeout(ctx, offlineStartupTimeout)
	defer stop()
	select {
	case <-initialized:
	case <-startup.Done():
		cancel()
		<-b.done
		return control.Response{}, errOfflineUnavailable
	}
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-startup.Done():
			cancel()
			<-b.done
			return control.Response{}, errOfflineUnavailable
		case <-tick.C:
			resp, err := transport.Call(startup, state, control.Request{Op: control.OpOverview})
			if err == nil && resp.GitHubApp == nil && resp.Overview != nil &&
				resp.Overview.Policy.Resource == resource && !resp.Overview.RuntimeEnabled && startup.Err() == nil {
				a.selected, a.owned = state, b
				return resp, nil
			}
		}
	}
}

func markOffline(dir string) error {
	marker, err := os.OpenFile(filepath.Join(dir, offlineMarker), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	if err := errors.Join(marker.Sync(), marker.Close()); err != nil {
		return err
	}
	directory, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(directory.Sync(), directory.Close())
}
