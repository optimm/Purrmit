// Package agentprofile stores local configuration for managed agent runs.
package agentprofile

import (
	"errors"
	"net/http"

	"github.com/optimm/Purrmit/internal/vault"
)

const (
	AgentCodex       = "codex"
	AgentClaude      = "claude"
	ActionModelsList = "openai.models.list"
	ActionAPIRead    = "api.read"
)

// Profile names a credential and bounds one supported agent action.
type Profile struct {
	Name           string
	Agent          string
	Credential     string
	Action         string
	Cap            int
	Minutes        int
	Method         string `json:"Method,omitempty"`
	Endpoint       string `json:"Endpoint,omitempty"`
	Field          string `json:"Field,omitempty"`
	RequireTouchID bool   `json:",omitempty"`

	// The generation changes every time the name is created.
	generation [16]byte
}

var (
	ErrInvalid     = errors.New("profile requires valid names, Codex or Claude Code, a supported action and scope, a cap of 1 to 10, and a duration of 1 to 15 minutes")
	ErrExists      = errors.New("an agent profile with that name already exists")
	ErrNotFound    = errors.New("agent profile not found")
	ErrUnavailable = errors.New("local agent profiles are unavailable")
)

// Validate checks whether p describes a supported agent run.
func Validate(p Profile) error {
	if !vault.ValidName(p.Name) || !vault.ValidName(p.Credential) ||
		(p.Agent != AgentCodex && p.Agent != AgentClaude) ||
		p.Cap < 1 || p.Cap > 10 || p.Minutes < 1 || p.Minutes > 15 {
		return ErrInvalid
	}
	switch p.Action {
	case ActionModelsList:
		if p.Method == "" && p.Endpoint == "" && p.Field == "" {
			return nil
		}
	case ActionAPIRead:
		if vault.ValidEndpoint(p.Method, p.Endpoint) &&
			(p.Field == "" || p.Method == http.MethodGet && vault.ValidField(p.Field)) {
			return nil
		}
	}
	return ErrInvalid
}
