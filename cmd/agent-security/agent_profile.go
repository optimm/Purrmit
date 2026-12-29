package main

import (
	"context"
	"errors"
	"io"
	"os"
	"time"

	"agent-security/internal/agentprofile"
	"agent-security/internal/vault"
)

const agentProfileUsage = `       purrmit agent profile NAME`

type verifiedProfile struct {
	snapshot       agentprofile.Profile
	load           func(string) (agentprofile.Profile, error)
	verifyLauncher func() bool
}

func runAgentProfile(ctx context.Context, args []string, out io.Writer) error {
	grant, err := loadProfileGrant(args, agentprofile.Load, bindCodexLauncher(os.Getppid, signedCodexProcess))
	if err != nil {
		return err
	}
	return serveLocalAgent(ctx, grant, out)
}

func loadProfileGrant(args []string, load func(string) (agentprofile.Profile, error), verifyLauncher func() bool) (agentGrant, error) {
	if len(args) != 1 || !vault.ValidName(args[0]) {
		return agentGrant{}, errors.New("expected agent profile NAME")
	}
	if !verifyLauncher() {
		return agentGrant{}, errors.New("agent profile requires a verified Codex CLI direct parent on macOS with cgo")
	}
	profile, err := load(args[0])
	if err != nil {
		return agentGrant{}, err
	}
	if profile.Name != args[0] || agentprofile.Validate(profile) != nil {
		return agentGrant{}, errors.New("invalid agent profile")
	}
	return agentGrant{
		name:     profile.Credential,
		cap:      profile.Cap,
		duration: time.Duration(profile.Minutes) * time.Minute,
		profile:  &verifiedProfile{snapshot: profile, load: load, verifyLauncher: verifyLauncher},
	}, nil
}

func bindCodexLauncher(parentPID func() int, verifyProcess func(int) bool) func() bool {
	pid := parentPID()
	return func() bool {
		return pid > 1 && parentPID() == pid && verifyProcess(pid) && parentPID() == pid
	}
}

func (profile *verifiedProfile) denial() string {
	if !profile.verifyLauncher() {
		return "launcher_unverified"
	}
	current, err := profile.load(profile.snapshot.Name)
	if err != nil {
		return "profile_unavailable"
	}
	if current != profile.snapshot {
		return "profile_changed"
	}
	return ""
}
