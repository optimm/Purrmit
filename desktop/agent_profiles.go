package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/optimm/Purrmit/internal/agentprofile"
	"github.com/optimm/Purrmit/internal/vault"
)

var (
	errAgentProfileDialog   = errors.New("Could not open the native profile removal dialog")
	errAgentProfileCanceled = errors.New("Profile removal canceled")
	errAgentProfilePolicy   = errors.New("The current credential usage policy does not allow this profile. Refresh the policy and adjust the profile")
	errTouchIDUnavailable   = errors.New("Touch ID is unavailable. On a supported Mac, enroll a fingerprint in System Settings and try again")
	errAgentExecutable      = errors.New("Could not locate the Purrmit executable")
)

func (a *App) AgentExecutable() (string, error) {
	path, err := os.Executable()
	if err != nil || !filepath.IsAbs(path) {
		return "", errAgentExecutable
	}
	return path, nil
}

func (a *App) ListAgentProfiles() ([]agentprofile.Profile, error) {
	if a.ctx.Err() != nil {
		return nil, agentprofile.ErrUnavailable
	}
	return agentprofile.List()
}

func (a *App) TouchIDAvailable() bool {
	return a.touchIDAvailable()
}

func (a *App) CreateAgentProfile(profile agentprofile.Profile) error {
	if err := agentprofile.Validate(profile); err != nil {
		return err
	}
	if profile.RequireTouchID && !a.TouchIDAvailable() {
		return errTouchIDUnavailable
	}
	a.vaultMu.Lock()
	defer a.vaultMu.Unlock()
	if a.credentials == nil || a.ctx.Err() != nil {
		return errVaultUnavailable
	}
	names, err := a.credentials.store.List()
	if errors.Is(err, vault.ErrUnavailable) || a.ctx.Err() != nil {
		return errVaultUnavailable
	}
	if err != nil {
		return errCredentialList
	}
	if !slices.Contains(names, profile.Credential) {
		return errCredentialNotFound
	}
	if a.credentialPolicies == nil || a.credentialPolicies.load == nil {
		return errCredentialPolicyUnavailable
	}
	policy, err := a.loadCredentialPolicy(profile.Credential)
	if err != nil {
		return err
	}
	if policy != nil && !policy.Allows(profile.Credential, profile.Agent, profile.Action,
		profile.Cap, time.Duration(profile.Minutes)*time.Minute, profile.RequireTouchID) {
		return errAgentProfilePolicy
	}
	return agentprofile.Create(profile)
}

func (a *App) DeleteAgentProfile(name string) error {
	if !vault.ValidName(name) {
		return agentprofile.ErrInvalid
	}
	a.vaultMu.Lock()
	defer a.vaultMu.Unlock()
	if a.vault == nil || a.vault.confirm == nil || a.ctx.Err() != nil {
		return agentprofile.ErrUnavailable
	}
	confirmed, err := a.vault.confirm("Remove agent profile "+name+"?",
		"Remove this saved profile from Purrmit?", "Remove Profile")
	if err != nil {
		return errAgentProfileDialog
	}
	if !confirmed {
		return errAgentProfileCanceled
	}
	if a.ctx.Err() != nil {
		return agentprofile.ErrUnavailable
	}
	return agentprofile.Delete(name)
}
