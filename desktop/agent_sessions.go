package main

import (
	"errors"
	"fmt"
	"slices"

	"github.com/optimm/Purrmit/internal/agentactivity"
	"github.com/optimm/Purrmit/internal/agentprofile"
)

var (
	errAgentSessionID       = errors.New("Invalid agent session ID")
	errAgentActivity        = errors.New("Agent session activity is unavailable")
	errAgentSessionInactive = errors.New("This agent session is no longer active")
	errAgentSessionDialog   = errors.New("Could not open the native agent session revocation dialog")
	errAgentSessionCanceled = errors.New("Agent session revocation canceled")
)

func (a *App) ListAgentSessions() ([]agentactivity.Session, error) {
	if a.ctx.Err() != nil {
		return nil, errAgentActivity
	}
	sessions, err := agentactivity.List()
	if err != nil {
		return nil, errAgentActivity
	}
	return sessions, nil
}

func (a *App) RevokeAgentSession(id string) error {
	if !agentactivity.ValidID(id) {
		return errAgentSessionID
	}
	a.vaultMu.Lock()
	defer a.vaultMu.Unlock()
	if a.vault == nil || a.vault.confirm == nil || a.ctx.Err() != nil {
		return errAgentActivity
	}
	sessions, err := a.ListAgentSessions()
	if err != nil {
		return err
	}
	index := slices.IndexFunc(sessions, func(session agentactivity.Session) bool { return session.ID == id })
	if index < 0 || sessions[index].Status != agentactivity.StatusActive {
		return errAgentSessionInactive
	}
	session := sessions[index]
	client := "Unverified stdio client"
	switch session.Agent {
	case agentprofile.AgentCodex:
		client = "Codex profile " + session.Profile
	case agentprofile.AgentClaude:
		client = "Claude Code profile " + session.Profile
	}
	message := fmt.Sprintf("%s\nCredential %s\nAction %s %s\n\nRevoking this session blocks future attempts. The server may still complete requests it already received.",
		client, session.Credential, session.Method, session.Action)
	confirmed, err := a.vault.confirm("Revoke agent session …"+id[len(id)-8:]+"?", message, "Revoke Session")
	if err != nil {
		return errAgentSessionDialog
	}
	if !confirmed {
		return errAgentSessionCanceled
	}
	if a.ctx.Err() != nil {
		return errAgentActivity
	}
	switch err := agentactivity.Revoke(id); {
	case err == nil:
		return nil
	case errors.Is(err, agentactivity.ErrRevoked), errors.Is(err, agentactivity.ErrExpired),
		errors.Is(err, agentactivity.ErrExhausted), errors.Is(err, agentactivity.ErrDenied),
		errors.Is(err, agentactivity.ErrClosed), errors.Is(err, agentactivity.ErrNotFound):
		return errAgentSessionInactive
	default:
		return errAgentActivity
	}
}
