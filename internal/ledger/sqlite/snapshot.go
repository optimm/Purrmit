package sqlite

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/optimm/Purrmit/internal/ledger"
	"github.com/optimm/Purrmit/internal/plan"
)

// The SQLite transaction commits one complete snapshot of the pilot's root.
// The disk types have no fields for upstream or projected response bodies.
type snapshot struct {
	Root  *storedRoot
	Calls []ledger.CallReceipt
}

type storedRoot struct {
	ID          string
	Version     int
	Digest      string
	Baseline    plan.VersionRef
	Approver    string
	ApprovedAt  time.Time
	Plan        plan.Plan
	RevokedAt   *time.Time
	RuntimeUsed bool `json:",omitempty"`
	Pin         string
	Used        int
	Grants      map[string]ledger.Grant
	Claims      []storedClaim
}

type storedClaim struct {
	Key      ledger.CallKey
	Digest   [32]byte
	Decision string
	Reason   string
}

func encodeSnapshot(state *ledger.State) ([]byte, error) {
	if err := validateState(state); err != nil {
		return nil, err
	}
	disk := snapshot{Calls: state.Calls}
	if r := state.Root; r != nil {
		disk.Root = &storedRoot{
			ID: r.ID, Version: r.Version, Digest: r.Digest, Baseline: r.Baseline, Approver: r.Approver,
			ApprovedAt: r.ApprovedAt, Plan: r.Plan, RevokedAt: r.RevokedAt, RuntimeUsed: r.RuntimeUsed,
			Pin: r.Pin, Used: r.Used, Grants: r.Grants,
			Claims: make([]storedClaim, 0, len(r.Claims)),
		}
		for key, claim := range r.Claims {
			record := storedClaim{Key: key, Digest: claim.Digest}
			if claim.Result != nil {
				record.Decision, record.Reason = claim.Result.Decision, claim.Result.Reason
			}
			disk.Root.Claims = append(disk.Root.Claims, record)
		}
		slices.SortFunc(disk.Root.Claims, func(a, b storedClaim) int {
			return cmp.Or(cmp.Compare(a.Key.ActorID, b.Key.ActorID), cmp.Compare(a.Key.Key, b.Key.Key))
		})
	}
	return json.Marshal(disk)
}

func decodeSnapshot(payload []byte) (ledger.State, error) {
	var disk snapshot
	if err := json.Unmarshal(payload, &disk); err != nil {
		return ledger.State{}, errors.New("invalid ledger snapshot encoding")
	}
	state := ledger.State{Calls: disk.Calls}
	if r := disk.Root; r != nil {
		state.Root = &ledger.Root{
			ID: r.ID, Version: r.Version, Digest: r.Digest, Baseline: r.Baseline, Approver: r.Approver,
			ApprovedAt: r.ApprovedAt, Plan: r.Plan, RevokedAt: r.RevokedAt, RuntimeUsed: r.RuntimeUsed,
			Pin: r.Pin, Used: r.Used, Grants: r.Grants,
			Claims: make(map[ledger.CallKey]ledger.Claim, len(r.Claims)),
		}
		for _, record := range r.Claims {
			claim := ledger.Claim{Digest: record.Digest}
			if record.Decision != "" || record.Reason != "" {
				claim.Result = &ledger.Result{Decision: record.Decision, Reason: record.Reason}
			}
			state.Root.Claims[record.Key] = claim
		}
	}
	// Exact round-tripping rejects missing, extra, duplicated, or noncanonical
	// fields, including malformed numbers and duplicate claim identifiers.
	canonical, err := encodeSnapshot(&state)
	if err != nil {
		return ledger.State{}, err
	}
	if !bytes.Equal(canonical, payload) {
		return ledger.State{}, errors.New("noncanonical ledger snapshot")
	}
	return state, nil
}

func copyProjectedResults(previous, next *ledger.State) {
	if previous.Root == nil || next.Root == nil {
		return
	}
	for key, claim := range next.Root.Claims {
		previousResult := previous.Root.Claims[key].Result
		if claim.Result != nil && claim.Result.Decision == "ok" && previousResult != nil {
			claim.Result.PR, claim.Result.Checks = previousResult.PR, previousResult.Checks
		}
	}
}

func recoverState(state *ledger.State, recoveredAt time.Time) {
	root := state.Root
	if root == nil {
		return
	}
	for key, claim := range root.Claims {
		switch {
		case claim.Result == nil:
			claim.Result = &ledger.Result{Decision: "unknown", Reason: "dispatch_uncertain"}
		case claim.Result.Decision == "ok":
			claim.Result = &ledger.Result{Decision: "unknown", Reason: "result_unavailable"}
		}
		root.Claims[key] = claim
	}
	for i := range state.Calls {
		call := &state.Calls[i]
		if call.Decision == "in_progress" && !call.Replay {
			call.Decision, call.Reason, call.FinishedAt = "unknown", "dispatch_uncertain", recoveredAt
		}
		for j := range call.Attempts {
			attempt := &call.Attempts[j]
			if attempt.Outcome == "reserved" {
				attempt.Outcome, attempt.Reason, attempt.FinishedAt = "unknown", "dispatch_uncertain", recoveredAt
			}
		}
	}
}
