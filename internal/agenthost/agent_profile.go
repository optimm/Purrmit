// Package agenthost serves local MCP sessions with native human approval.
package agenthost

import (
	"context"
	"errors"
	"io"
	"os"
	"time"

	"github.com/optimm/Purrmit/internal/agentprofile"
	"github.com/optimm/Purrmit/internal/vault"
)

type verifiedProfile struct {
	snapshot       agentprofile.Profile
	load           func(string) (agentprofile.Profile, error)
	verifyLauncher func() bool
}

// RunProfile serves the named managed profile over stdio.
func RunProfile(ctx context.Context, args []string, out io.Writer) error {
	grant, err := loadProfileGrant(args, agentprofile.Load, bindLauncher(os.Getppid, signedAgentProcess))
	if err != nil {
		return err
	}
	return serveLocalAgent(ctx, grant, out)
}

func loadProfileGrant(args []string, load func(string) (agentprofile.Profile, error), verifyLauncher func(string) bool) (agentGrant, error) {
	if len(args) != 1 || !vault.ValidName(args[0]) {
		return agentGrant{}, errors.New("expected agent profile NAME")
	}
	var launcher string
	switch {
	case verifyLauncher(agentprofile.AgentCodex):
		launcher = agentprofile.AgentCodex
	case verifyLauncher(agentprofile.AgentClaude):
		launcher = agentprofile.AgentClaude
	default:
		return agentGrant{}, errors.New("agent profile requires a verified Codex CLI or Claude Code direct parent on macOS with cgo")
	}
	profile, err := load(args[0])
	if err != nil {
		return agentGrant{}, err
	}
	if profile.Name != args[0] || agentprofile.Validate(profile) != nil {
		return agentGrant{}, errors.New("invalid agent profile")
	}
	if profile.Agent != launcher {
		return agentGrant{}, errors.New("agent profile requires its configured agent as the verified direct parent")
	}
	return agentGrant{
		name:     profile.Credential,
		cap:      profile.Cap,
		duration: time.Duration(profile.Minutes) * time.Minute,
		profile:  &verifiedProfile{snapshot: profile, load: load, verifyLauncher: func() bool { return verifyLauncher(launcher) }},
	}, nil
}

func bindLauncher(parentPID func() int, verifyProcess func(int, string) bool) func(string) bool {
	pid := parentPID()
	return func(agent string) bool {
		return pid > 1 && parentPID() == pid && verifyProcess(pid, agent) && parentPID() == pid
	}
}

func (profile *verifiedProfile) launcherLabel() string {
	switch profile.snapshot.Agent {
	case agentprofile.AgentClaude:
		return "Anthropic Claude Code"
	case agentprofile.AgentCodex:
		return "OpenAI Codex CLI"
	default:
		return ""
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
