package main

import (
	"context"
	"net/http"

	"github.com/optimm/Purrmit/internal/agentprofile"
	"github.com/optimm/Purrmit/internal/permissiondraft"
)

// PermissionDraft holds the proposed values for the desktop permission form.
type PermissionDraft = permissiondraft.Draft

const (
	permissionDraftInputLimit    = permissiondraft.InputLimit
	permissionDraftResponseLimit = permissiondraft.ResponseLimit
	permissionDraftPrompt        = permissiondraft.Prompt
)

var (
	errPermissionDraftInput   = permissiondraft.ErrInput
	errPermissionDraftOffline = permissiondraft.ErrOffline
	errPermissionDraftBusy    = permissiondraft.ErrBusy
	errPermissionDraftOutput  = permissiondraft.ErrOutput
	permissionDraftClient     = permissiondraft.NewLocalClient()
)

// ReviewAgentPermissions returns a verified draft or questions for the user.
func (a *App) ReviewAgentPermissions(text string) (permissiondraft.Result, error) {
	return permissiondraft.Review(a.ctx, text)
}

// InterpretAgentPermissions sends a conversational request for suggestions only.
func (a *App) InterpretAgentPermissions(text string) (permissiondraft.Suggestion, error) {
	return permissiondraft.Interpret(a.ctx, text)
}

// ValidatePermissionSuggestion checks a complete user-confirmed setup draft.
func (a *App) ValidatePermissionSuggestion(draft permissiondraft.Draft) (permissiondraft.Draft, error) {
	profile := agentprofile.Profile{
		Name:       "draft",
		Credential: "draft",
		Agent:      draft.Agent,
		Cap:        draft.Cap,
		Minutes:    draft.Minutes,
	}
	// These scopes correspond to the built-in setup choices. The user's
	// credential and profile name are selected later in the regular wizard.
	switch draft.Integration {
	case "openai":
		profile.Action = agentprofile.ActionModelsList
	case "github":
		profile.Action, profile.Method = agentprofile.ActionAPIRead, http.MethodGet
		profile.Endpoint, profile.Field = "https://api.github.com/user", "login"
	case "gitlab":
		profile.Action, profile.Method = agentprofile.ActionAPIRead, http.MethodGet
		profile.Endpoint, profile.Field = "https://gitlab.com/api/v4/user", "username"
	case "cloudflare":
		profile.Action, profile.Method = agentprofile.ActionAPIRead, http.MethodGet
		profile.Endpoint, profile.Field = "https://api.cloudflare.com/client/v4/user/tokens/verify", "success"
	default:
		return permissiondraft.Draft{}, agentprofile.ErrInvalid
	}
	if err := agentprofile.Validate(profile); err != nil {
		return permissiondraft.Draft{}, err
	}
	return draft, nil
}

// DraftAgentPermissions proposes form values from a user instruction using the local model.
func (a *App) DraftAgentPermissions(text string) (PermissionDraft, error) {
	return legacyPermissionDraft(a.ReviewAgentPermissions(text))
}

func draftAgentPermissions(ctx context.Context, client *http.Client, text string) (PermissionDraft, error) {
	return legacyPermissionDraft(permissiondraft.ReviewWithTransport(ctx, client.Transport, text))
}

func legacyPermissionDraft(result permissiondraft.Result, err error) (PermissionDraft, error) {
	if err != nil {
		return PermissionDraft{}, err
	}
	if result.Draft == nil {
		return PermissionDraft{}, errPermissionDraftInput
	}
	return *result.Draft, nil
}

func explicitPermissionDraft(text string) (PermissionDraft, bool) {
	return permissiondraft.Explicit(text)
}
