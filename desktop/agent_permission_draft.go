package main

import (
	"context"
	"net/http"

	"agent-security/internal/permissiondraft"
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
