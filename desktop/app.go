package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/optimm/Purrmit/internal/agenthost"
	"github.com/optimm/Purrmit/internal/control"
	"github.com/optimm/Purrmit/internal/transport"
)

var (
	errBrokerUnavailable  = errors.New("could not reach the local broker. Start it with the same state directory")
	errInvalidPreview     = errors.New("duration or request cap is outside the broker policy")
	errInvalidProfileName = errors.New("a profile name is required")
)

// App exposes the desktop review actions for one state directory.
type App struct {
	state   string
	offline string
	ctx     context.Context
	cancel  context.CancelFunc

	mu       sync.Mutex
	selected string
	owned    *offlineBroker

	vaultMu            sync.Mutex
	vault              *vaultActions
	credentials        *credentialActions
	credentialPolicies *credentialPolicyActions

	touchIDAvailable func() bool
	chooseMCPProject func() (string, error)
	localModel       localModelRuntime
}

func newApp(state string, defaultState bool) *App {
	ctx, cancel := context.WithCancel(context.Background())
	a := &App{
		state: state, ctx: ctx, cancel: cancel,
		touchIDAvailable: agenthost.TouchIDAvailable,
		localModel:       newLocalModelRuntime(),
	}
	if defaultState {
		a.offline = filepath.Join(filepath.Dir(state), ".agent-security-desktop")
	} else {
		a.selected = state
	}
	return a
}

func (a *App) close() {
	a.cancel()
	a.localModel.waitForCleanup()
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.owned != nil {
		<-a.owned.done
	}
}

func desktopState(args []string) (string, error) {
	flags := flag.NewFlagSet("agent-security-desktop", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	state := flags.String("state", "", "broker state directory")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 {
		return "", errors.New("expected --state DIR")
	}
	if *state == "" {
		if flags.NFlag() != 0 {
			return "", errors.New("expected a nonempty state directory")
		}
		home, err := os.UserHomeDir()
		if err != nil || !filepath.IsAbs(home) {
			return "", errors.New("home directory is unavailable. Pass --state DIR")
		}
		*state = filepath.Join(home, ".agent-security")
	}
	dir, err := filepath.Abs(*state)
	if err != nil {
		return "", errors.New("could not resolve the state directory")
	}
	return dir, nil
}

func (a *App) Overview() (string, error) {
	return a.call(control.Request{Op: control.OpOverview})
}

func (a *App) CreateProfile(name string, humanOnly, checks bool, minutes, cap int, credential string) (string, error) {
	return a.call(control.Request{Op: control.OpCreateProfile, Profile: &control.Profile{
		Name: name, HumanOnly: humanOnly, Checks: checks, Minutes: minutes, Cap: cap, Credential: credential,
	}})
}

func (a *App) DeleteProfile(name string) (string, error) {
	if name == "" {
		return "", errInvalidProfileName
	}
	return a.call(control.Request{Op: control.OpDeleteProfile, ProfileName: name})
}

func (a *App) Preview(checks, humanOnly bool, minutes, cap int) (string, error) {
	return a.preview("", checks, humanOnly, minutes, cap)
}

func (a *App) PreviewProfile(name string, checks, humanOnly bool, minutes, cap int) (string, error) {
	if name == "" {
		return "", errInvalidProfileName
	}
	return a.preview(name, checks, humanOnly, minutes, cap)
}

func (a *App) preview(name string, checks, humanOnly bool, minutes, cap int) (string, error) {
	resp, err := a.request(control.Request{Op: control.OpOverview})
	if err != nil {
		return "", err
	}
	if resp.Overview == nil {
		return "", errors.New("the local broker did not return its policy")
	}
	policy := resp.Overview.Policy
	if minutes < 1 || int64(minutes) > int64(policy.MaxDuration/time.Minute) || cap < 1 || cap > policy.MaxCap {
		return "", errInvalidPreview
	}
	return a.call(control.Request{
		Op: control.OpPreview, Repo: policy.Resource.Repo, PR: policy.Resource.PR, ProfileName: name,
		Duration: time.Duration(minutes) * time.Minute, Cap: cap, Checks: checks, HumanOnly: humanOnly,
	})
}

func (a *App) Approve(version int, digest string) (string, error) {
	return a.call(control.Request{Op: control.OpApprove, Version: version, Digest: digest})
}

func (a *App) Reject(version int, digest string) (string, error) {
	return a.call(control.Request{Op: control.OpReject, Version: version, Digest: digest})
}

func (a *App) Run(grant string) (string, error) {
	return a.call(control.Request{Op: control.OpRun, GrantID: grant})
}

func (a *App) Read(grant string) (string, error) {
	return a.call(control.Request{Op: control.OpRead, GrantID: grant})
}

func (a *App) Revoke(grant string) (string, error) {
	return a.call(control.Request{Op: control.OpRevoke, GrantID: grant})
}

func (a *App) call(req control.Request) (string, error) {
	return displayResponse(a.request(req))
}

func displayResponse(resp control.Response, err error) (string, error) {
	if err != nil {
		return "", err
	}
	data, err := json.Marshal(resp)
	if err != nil {
		return "", errors.New("could not display the broker response")
	}
	return string(data), nil
}

func (a *App) request(req control.Request) (control.Response, error) {
	a.mu.Lock()
	if a.selected == "" && req.Op == control.OpOverview {
		defer a.mu.Unlock()
		return a.discover()
	}
	state, owned := a.selected, a.owned
	a.mu.Unlock()
	if state == "" || a.ctx.Err() != nil || owned.stopped() {
		return control.Response{}, errBrokerUnavailable
	}
	resp, err := transport.Call(a.ctx, state, req)
	if owned.stopped() {
		return control.Response{}, errBrokerUnavailable
	}
	return publicResponse(resp, err)
}

func publicResponse(resp control.Response, err error) (control.Response, error) {
	if err == nil {
		return resp, nil
	}
	if public := control.ErrorFromPublic(err.Error()); err == public {
		return control.Response{}, public
	}
	return control.Response{}, errBrokerUnavailable
}
