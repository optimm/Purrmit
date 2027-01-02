package sqlite

import (
	"encoding/hex"
	"errors"
	"reflect"
	"strings"

	"github.com/optimm/Purrmit/internal/ledger"
	"github.com/optimm/Purrmit/internal/plan"
)

func validateState(s *ledger.State) error {
	root := s.Root
	if root == nil {
		if len(s.Calls) != 0 {
			return errors.New("ledger call history is missing its root")
		}
		return nil
	}
	if err := validateRoot(root); err != nil {
		return err
	}
	pending := make(map[string]int)
	for key, claim := range root.Claims {
		if _, ok := root.Grants[key.ActorID]; !ok || !validDigest(key.Key) {
			return errors.New("invalid ledger claim key")
		}
		if claim.Result == nil {
			pending[key.ActorID]++
		} else if !validDecision(claim.Result.Decision, claim.Result.Reason) || claim.Result.Decision == "in_progress" {
			return errors.New("invalid ledger claim state")
		}
	}
	charged := 0
	for _, call := range s.Calls {
		if err := validateCall(root, call); err != nil {
			return err
		}
		if call.Decision == "in_progress" && !call.Replay {
			pending[call.ActorID]--
		}
		attempts := len(call.Attempts)
		if attempts > root.Used-charged {
			return errors.New("ledger reservations exceed recorded usage")
		}
		charged += attempts
	}
	if charged != root.Used {
		return errors.New("ledger usage does not match recorded reservations")
	}
	for _, count := range pending {
		if count != 0 {
			return errors.New("ledger in-progress calls do not match pending claims")
		}
	}
	return nil
}

func validateRoot(root *ledger.Root) error {
	p := root.Plan
	if root.ID == "" || root.Approver != p.Creator ||
		root.ApprovedAt.IsZero() || !root.ApprovedAt.Before(p.Deadline) ||
		root.Used < 0 || root.Used > p.Cap || !validPin(root.Pin) ||
		(root.RevokedAt != nil && (root.RevokedAt.IsZero() || root.RevokedAt.After(p.Deadline))) {
		return errors.New("invalid ledger root or approval")
	}
	// Validate the stored plan's structure without using today's broker policy.
	// Current policy is checked separately on every authorization.
	structuralPolicy := plan.Policy{
		Human: p.Creator, Resource: p.Resource, Roles: p.Roles, Actions: p.Actions,
		MaxDuration: p.Duration, MaxCap: p.Cap,
	}
	humanOnly := plan.IsHumanOnly(p)
	if humanOnly {
		structuralPolicy.HumanPerform = p.Roles[0].Perform
	}
	roles := make(map[string]plan.Role, len(p.Roles))
	for _, role := range p.Roles {
		roles[role.ID] = role
		if role.ID == plan.Coordinator {
			structuralPolicy.HumanDelegate = role.Delegate
		}
	}
	if err := plan.Validate(p, structuralPolicy); err != nil {
		return errors.New("invalid stored effective plan")
	}
	if err := plan.VerifyDigest(p, root.Version, root.Baseline, root.Digest); err != nil {
		return errors.New("stored effective plan does not match its approval")
	}
	if humanOnly {
		grant, ok := root.Grants[p.Creator]
		if !ok || len(root.Grants) != 1 || grant.ID == "" || grant.ID == root.ID || grant.ParentID != root.ID {
			return errors.New("missing or invalid direct human grant")
		}
		if !root.RuntimeUsed && (len(root.Claims) != 0 || root.Used != 0 || root.Pin != "") {
			return errors.New("unstarted direct human grant has recorded activity")
		}
		return nil
	}
	coordinator, ok := root.Grants[plan.Coordinator]
	if !ok || coordinator.ParentID != root.ID {
		return errors.New("missing or invalid coordinator grant")
	}
	for actor, grant := range root.Grants {
		if role, ok := roles[actor]; !ok || grant.ID == "" || grant.ID == grant.ParentID ||
			(actor != plan.Coordinator && (role.Parent != plan.Coordinator || grant.ParentID != coordinator.ID)) {
			return errors.New("invalid stored grant binding")
		}
	}
	return nil
}

func validateCall(root *ledger.Root, call ledger.CallReceipt) error {
	if call.Resource != root.Plan.Resource || !validPin(call.Pin) || call.EndTime.IsZero() ||
		call.Used < len(call.Attempts) || call.Used > root.Used ||
		!validDecision(call.Decision, call.Reason) {
		return errors.New("invalid ledger call receipt")
	}
	active := call.Decision == "in_progress" && !call.Replay
	if active != call.FinishedAt.IsZero() || (call.Replay && len(call.Attempts) != 0) {
		return errors.New("invalid ledger call lifecycle")
	}
	if call.ActorID == "" {
		if call.GrantID != "" || len(call.Attempts) != 0 || active {
			return errors.New("unbound ledger call has a grant or reservation")
		}
	} else if grant, ok := root.Grants[call.ActorID]; !ok || grant.ID != call.GrantID ||
		(plan.IsHumanOnly(root.Plan) && !root.RuntimeUsed) {
		return errors.New("invalid ledger call actor binding")
	}
	switch call.Action {
	case plan.PRRead, plan.ChecksList, "github.pr.merge", "unrecognized":
	default:
		return errors.New("invalid ledger audit action")
	}
	for _, attempt := range call.Attempts {
		if attempt.Page < 1 || attempt.ReservedAt.IsZero() ||
			(attempt.Outcome == "reserved") != attempt.FinishedAt.IsZero() {
			return errors.New("invalid ledger reservation")
		}
		switch attempt.Outcome {
		case "reserved":
			if !active || attempt.Reason != "" {
				return errors.New("invalid ledger reservation state")
			}
		case "response", "upstream_error", "retryable_error":
			if attempt.Reason != "" {
				return errors.New("invalid ledger attempt reason")
			}
		case "unknown":
			if attempt.Reason != "dispatch_uncertain" {
				return errors.New("invalid ledger uncertain attempt")
			}
		default:
			return errors.New("invalid ledger attempt outcome")
		}
	}
	return nil
}

func validDigest(s string) bool { return validHex(s, 64) && s == strings.ToLower(s) }
func validPin(s string) bool    { return s == "" || validHex(s, 40) }

func validHex(s string, length int) bool {
	if len(s) != length {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func validDecision(decision, reason string) bool {
	switch reason {
	case "allowed":
		return decision == "ok"
	case "call_in_progress":
		return decision == "in_progress"
	case "invalid_identity", "revoked", "expired", "policy_changed", "invalid_idempotency_key",
		"idempotency_conflict", "resource_not_allowed", "action_not_allowed":
		return decision == "denied"
	case "invalid_metadata", "head_not_pinned", "incomplete_checks", "pagination_limit",
		"upstream_error", "head_changed", "dispatch_uncertain", "result_unavailable":
		return decision == "unknown"
	case "budget_exhausted":
		return decision == "denied" || decision == "unknown"
	default:
		return false
	}
}

func validateTransition(previous, next *ledger.State) error {
	old := previous.Root
	if old == nil {
		return nil
	}
	root := next.Root
	if root == nil || old.ID != root.ID || old.Version != root.Version || old.Digest != root.Digest || old.Baseline != root.Baseline ||
		old.Approver != root.Approver || !old.ApprovedAt.Equal(root.ApprovedAt) || !reflect.DeepEqual(old.Plan, root.Plan) ||
		root.Used < old.Used || (old.Pin != "" && old.Pin != root.Pin) ||
		(old.RuntimeUsed && !root.RuntimeUsed) ||
		(old.RevokedAt != nil && (root.RevokedAt == nil || !old.RevokedAt.Equal(*root.RevokedAt))) ||
		len(previous.Calls) > len(next.Calls) {
		return errors.New("ledger transaction attempted to reset committed root state")
	}
	for actor, grant := range old.Grants {
		if root.Grants[actor] != grant {
			return errors.New("ledger transaction attempted to change a grant binding")
		}
	}
	for key, claim := range old.Claims {
		current, ok := root.Claims[key]
		if !ok || current.Digest != claim.Digest ||
			(claim.Result != nil && (current.Result == nil || current.Result.Decision != claim.Result.Decision ||
				current.Result.Reason != claim.Result.Reason)) {
			return errors.New("ledger transaction attempted to change a committed claim")
		}
	}
	for i, call := range previous.Calls {
		current := next.Calls[i]
		if call.FinishedAt.IsZero() {
			if len(current.Attempts) < len(call.Attempts) {
				return errors.New("ledger transaction attempted to remove a reservation")
			}
		} else if !reflect.DeepEqual(call, current) {
			return errors.New("ledger transaction attempted to edit a completed call")
		}
	}
	return nil
}
