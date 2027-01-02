// Package credentialpolicy stores local restrictions on agent credential use.
package credentialpolicy

import (
	"errors"
	"time"

	"github.com/optimm/Purrmit/internal/agentprofile"
	"github.com/optimm/Purrmit/internal/vault"
)

const (
	AgentCodex       = agentprofile.AgentCodex
	AgentClaude      = agentprofile.AgentClaude
	AgentEither      = "either"
	AgentBlocked     = "blocked"
	ActionModelsList = agentprofile.ActionModelsList
	ActionAPIRead    = agentprofile.ActionAPIRead
)

// Policy constrains the verified agents and scope allowed to use one credential.
type Policy struct {
	Credential     string
	Agent          string
	Action         string
	Cap            int
	Minutes        int
	RequireTouchID bool
}

type store struct {
	home string
}

var (
	ErrInvalid     = errors.New("credential policy requires a valid credential, agent and action, a cap of 1 to 10, and a duration of 1 to 15 minutes")
	ErrUnavailable = errors.New("local credential policies are unavailable")
)

// Validate checks every policy field, including the scope of a blocked policy.
func Validate(p Policy) error {
	if !vault.ValidName(p.Credential) || p.Cap < 1 || p.Cap > 10 || p.Minutes < 1 || p.Minutes > 15 {
		return ErrInvalid
	}
	switch p.Agent {
	case AgentCodex, AgentClaude, AgentEither, AgentBlocked:
	default:
		return ErrInvalid
	}
	switch p.Action {
	case ActionModelsList, ActionAPIRead:
		return nil
	default:
		return ErrInvalid
	}
}

// Allows checks whether a validated policy permits a validated managed scope.
func (p Policy) Allows(credential, agent, action string, cap int, duration time.Duration, requireTouchID bool) bool {
	if p.Credential != credential {
		return false
	}
	switch p.Agent {
	case AgentCodex, AgentClaude:
		if p.Agent != agent {
			return false
		}
	case AgentEither:
		if agent != AgentCodex && agent != AgentClaude {
			return false
		}
	default:
		return false
	}
	return p.Action == action && cap <= p.Cap && duration <= time.Duration(p.Minutes)*time.Minute &&
		(!p.RequireTouchID || requireTouchID)
}

// Load returns the policy for name, or nil if no policy has been set.
func Load(name string) (*Policy, error) {
	if !vault.ValidName(name) {
		return nil, ErrInvalid
	}
	store, err := accountStore()
	if err != nil {
		return nil, err
	}
	return store.load(name)
}

// Save creates or replaces the policy for p.Credential.
func Save(p Policy) error {
	if err := Validate(p); err != nil {
		return err
	}
	store, err := accountStore()
	if err != nil {
		return err
	}
	return store.save(p)
}

// Remove clears any policy for name.
func Remove(name string) error {
	if !vault.ValidName(name) {
		return ErrInvalid
	}
	store, err := accountStore()
	if err != nil {
		return err
	}
	return store.remove(name)
}
