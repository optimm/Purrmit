package main

import (
	"errors"
	"fmt"
	"slices"

	"github.com/optimm/Purrmit/internal/credentialpolicy"
	"github.com/optimm/Purrmit/internal/vault"
)

var (
	errCredentialPolicyUnavailable = errors.New("Credential usage policies are unavailable")
	errCredentialPolicyInvalid     = errors.New("Choose a supported launcher and action, 1 to 10 attempts, and 1 to 15 minutes")
	errCredentialPolicyLoad        = errors.New("Could not load the credential usage policy")
	errCredentialPolicySave        = errors.New("Could not save the credential usage policy")
	errCredentialPolicyReset       = errors.New("Could not reset the credential usage policy")
	errCredentialPolicyChanged     = errors.New("The credential usage policy changed. Refresh and try again")
	errCredentialPolicyDialog      = errors.New("Could not open the native credential usage policy dialog")
	errCredentialPolicyCanceled    = errors.New("Credential usage policy change canceled")
)

type credentialPolicyActions struct {
	load   func(string) (*credentialpolicy.Policy, error)
	save   func(credentialpolicy.Policy) error
	remove func(string) error
}

func (a *App) GetCredentialPolicy(name string) (*credentialpolicy.Policy, error) {
	if !vault.ValidName(name) {
		return nil, errCredentialName
	}
	a.vaultMu.Lock()
	defer a.vaultMu.Unlock()
	if err := a.checkCredentialPolicyTarget(name); err != nil {
		return nil, err
	}
	return a.loadCredentialPolicy(name)
}

func (a *App) SaveCredentialPolicy(policy credentialpolicy.Policy) error {
	if !vault.ValidName(policy.Credential) {
		return errCredentialName
	}
	if credentialpolicy.Validate(policy) != nil {
		return errCredentialPolicyInvalid
	}
	a.vaultMu.Lock()
	defer a.vaultMu.Unlock()
	if err := a.checkCredentialPolicyTarget(policy.Credential); err != nil {
		return err
	}
	message := credentialPolicyScope(policy) + "\n\nApply to local Purrmit MCP sessions under this OS account. Manual and unverified MCP use will be blocked. Any permitted session still requires human approval."
	if err := a.confirmCredentialPolicy("Save usage policy for "+policy.Credential+"?", message, "Save Policy"); err != nil {
		return err
	}
	if err := a.checkCredentialPolicyTarget(policy.Credential); err != nil {
		return err
	}
	if err := a.credentialPolicies.save(policy); err != nil {
		return errCredentialPolicySave
	}
	return nil
}

func (a *App) RemoveCredentialPolicy(name string) error {
	if !vault.ValidName(name) {
		return errCredentialName
	}
	a.vaultMu.Lock()
	defer a.vaultMu.Unlock()
	if err := a.checkCredentialPolicyTarget(name); err != nil {
		return err
	}
	policy, err := a.loadCredentialPolicy(name)
	if err != nil || policy == nil {
		return err
	}
	message := credentialPolicyScope(*policy) + "\n\nRemove these local MCP restrictions for this OS account. Managed profiles and manual sessions will follow their normal approval flows."
	if err := a.confirmCredentialPolicy("Reset usage policy for "+name+"?", message, "Reset Policy"); err != nil {
		return err
	}
	if err := a.checkCredentialPolicyTarget(name); err != nil {
		return err
	}
	current, err := a.loadCredentialPolicy(name)
	if err != nil {
		return err
	}
	if current == nil || *current != *policy {
		return errCredentialPolicyChanged
	}
	if err := a.credentialPolicies.remove(name); err != nil {
		return errCredentialPolicyReset
	}
	return nil
}

// Policy bridge helpers run under vaultMu.
func (a *App) checkCredentialPolicyTarget(name string) error {
	if a.credentialPolicies == nil || a.credentials == nil || a.ctx.Err() != nil {
		return errCredentialPolicyUnavailable
	}
	names, err := a.credentials.store.List()
	if errors.Is(err, vault.ErrUnavailable) || a.ctx.Err() != nil {
		return errCredentialPolicyUnavailable
	}
	if err != nil {
		return errCredentialList
	}
	if !slices.Contains(names, name) {
		return errCredentialNotFound
	}
	return nil
}

func (a *App) loadCredentialPolicy(name string) (*credentialpolicy.Policy, error) {
	policy, err := a.credentialPolicies.load(name)
	if err != nil || (policy != nil && (policy.Credential != name || credentialpolicy.Validate(*policy) != nil)) {
		return nil, errCredentialPolicyLoad
	}
	if a.ctx.Err() != nil {
		return nil, errCredentialPolicyUnavailable
	}
	return policy, nil
}

func (a *App) confirmCredentialPolicy(title, message, action string) error {
	if a.vault == nil || a.vault.confirm == nil || a.ctx.Err() != nil {
		return errCredentialPolicyUnavailable
	}
	confirmed, err := a.vault.confirm(title, message, action)
	if err != nil {
		return errCredentialPolicyDialog
	}
	if !confirmed {
		return errCredentialPolicyCanceled
	}
	return nil
}

func credentialPolicyScope(policy credentialpolicy.Policy) string {
	launcher := map[string]string{
		credentialpolicy.AgentCodex:   "Verified Codex CLI",
		credentialpolicy.AgentClaude:  "Verified Claude Code",
		credentialpolicy.AgentEither:  "Verified Codex CLI or Claude Code",
		credentialpolicy.AgentBlocked: "Block all local MCP use",
	}[policy.Agent]
	touchID := "Optional in managed profile"
	if policy.RequireTouchID {
		touchID = "Required in managed profile"
	}
	return fmt.Sprintf("Credential %s\nLauncher: %s\nAction: %s\nMaximum per session: %d upstream attempts, %d minutes\nTouch ID: %s",
		policy.Credential, launcher, policy.Action, policy.Cap, policy.Minutes, touchID)
}
