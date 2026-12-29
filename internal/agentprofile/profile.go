// Package agentprofile stores local configuration for managed agent runs.
package agentprofile

import (
	"errors"

	"agent-security/internal/vault"
)

const (
	AgentCodex       = "codex"
	ActionModelsList = "openai.models.list"
)

// Profile names a credential and bounds one supported agent action.
type Profile struct {
	Name       string
	Agent      string
	Credential string
	Action     string
	Cap        int
	Minutes    int

	// The generation changes every time the name is created.
	generation [16]byte
}

var (
	ErrInvalid     = errors.New("profile requires lowercase names, Codex, OpenAI models list, a cap of 1 to 10, and a duration of 1 to 15 minutes")
	ErrExists      = errors.New("an agent profile with that name already exists")
	ErrNotFound    = errors.New("agent profile not found")
	ErrUnavailable = errors.New("local agent profiles are unavailable")
)

// Validate checks whether p describes a supported agent run.
func Validate(p Profile) error {
	if !vault.ValidName(p.Name) || !vault.ValidName(p.Credential) ||
		p.Agent != AgentCodex || p.Action != ActionModelsList ||
		p.Cap < 1 || p.Cap > 10 || p.Minutes < 1 || p.Minutes > 15 {
		return ErrInvalid
	}
	return nil
}
