package broker

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/optimm/Purrmit/internal/ledger"
	"github.com/optimm/Purrmit/internal/plan"
)

const (
	OK         = "ok"
	Denied     = "denied"
	InProgress = "in_progress"
	Unknown    = "unknown"
)

type Call struct {
	Action   string
	Resource plan.Resource
	Key      string
}

type Result = ledger.Result
type PR = ledger.PR
type Check = ledger.Check

type dispatch struct {
	input   Call
	session Session
	entry   int
	claim   ledger.CallKey
	fields  []string
	pin     string
}

func (b *Broker) Call(session Session, input Call) Result {
	d, prior := b.begin(session, input)
	if d == nil {
		return prior
	}
	var result Result
	var head string
	if input.Action == plan.PRRead {
		result, head = b.readPR(d)
	} else {
		result = b.listChecks(d)
	}
	if result.Reason == ledgerUnavailable {
		return result
	}
	return b.finish(d, result, head)
}

func (b *Broker) begin(session Session, input Call) (*dispatch, Result) {
	var d *dispatch
	var result Result
	if err := b.ledger.Transaction(func(state *ledger.State) {
		root := state.Root
		if root == nil {
			result = outcome(Denied, "invalid_identity")
			return
		}
		now := b.now().UTC()
		end, _ := root.End(now)
		entry := ledger.CallReceipt{Action: auditAction(input.Action), Resource: root.Plan.Resource,
			Pin: root.Pin, Used: root.Used, EndTime: end}
		if b.binding(root, session) {
			entry.ActorID, entry.GrantID = session.actorID, session.grantID
		}
		defer func() {
			if d == nil {
				completeEntry(root, &entry, now, result)
			}
			state.Calls = append(state.Calls, entry)
		}()

		if reason := b.sessionAccess(root, session, now); reason != "" {
			result = outcome(Denied, reason)
			return
		}
		if strings.TrimSpace(input.Key) == "" {
			result = outcome(Denied, "invalid_idempotency_key")
			return
		}
		keyDigest := sha256.Sum256([]byte(input.Key))
		key := ledger.CallKey{ActorID: session.actorID, Key: hex.EncodeToString(keyDigest[:])}
		digest := sha256.Sum256([]byte(fmt.Sprintf("%q:%q:%d", input.Action, input.Resource.Repo, input.Resource.PR)))
		if claim, exists := root.Claims[key]; exists {
			switch {
			case claim.Digest != digest:
				result = outcome(Denied, "idempotency_conflict")
			case claim.Result == nil:
				entry.Replay = true
				result = outcome(InProgress, "call_in_progress")
			default:
				entry.Replay = true
				result = cloneResult(*claim.Result)
			}
			return
		}
		defer func() {
			claim := ledger.Claim{Digest: digest}
			if d == nil {
				claim.Result = &result
			}
			root.Claims[key] = claim
		}()
		if input.Resource != root.Plan.Resource {
			result = outcome(Denied, "resource_not_allowed")
			return
		}
		role := findRole(root.Plan, session.actorID)
		if !slices.Contains(role.Perform, input.Action) {
			result = outcome(Denied, "action_not_allowed")
			return
		}
		for _, action := range root.Plan.Actions {
			if action.Name == input.Action {
				d = &dispatch{input: input, session: session, entry: len(state.Calls),
					claim: key, fields: slices.Clone(action.Fields), pin: root.Pin}
				entry.Decision, entry.Reason = InProgress, "call_in_progress"
				return
			}
		}
		result = outcome(Denied, "action_not_allowed")
	}); err != nil {
		return nil, outcome(Unknown, ledgerUnavailable)
	}
	return d, result
}

func (b *Broker) reserve(d *dispatch, page int) (int, Result) {
	var index int
	var result Result
	if err := b.ledger.Transaction(func(state *ledger.State) {
		root := state.Root
		now := b.now().UTC()
		if reason := b.sessionAccess(root, d.session, now); reason != "" {
			result = outcome(Denied, reason)
			return
		}
		entry := &state.Calls[d.entry]
		if root.Used >= root.Plan.Cap {
			decision := Denied
			if len(entry.Attempts) > 0 {
				decision = Unknown
			}
			result = outcome(decision, "budget_exhausted")
			return
		}
		index = len(entry.Attempts)
		entry.Attempts = append(entry.Attempts, ledger.Attempt{Page: page, Outcome: "reserved", ReservedAt: now})
		root.Used++
		entry.Used = root.Used
	}); err != nil {
		return 0, outcome(Unknown, ledgerUnavailable)
	}
	return index, result
}

func (b *Broker) recordAttempt(d *dispatch, index int, result string) error {
	return b.ledger.Transaction(func(state *ledger.State) {
		attempt := &state.Calls[d.entry].Attempts[index]
		attempt.Outcome, attempt.FinishedAt = result, b.now().UTC()
	})
}

func (b *Broker) finish(d *dispatch, result Result, metadataHead string) Result {
	if err := b.ledger.Transaction(func(state *ledger.State) {
		root := state.Root
		entry := &state.Calls[d.entry]
		now := b.now().UTC()
		if reason := b.sessionAccess(root, d.session, now); reason != "" {
			entry.Suppressed = len(entry.Attempts) > 0
			result = outcome(Denied, reason)
		}
		if result.Decision == OK && metadataHead != "" {
			if root.Pin == "" {
				root.Pin = metadataHead
			} else if root.Pin != metadataHead {
				result = outcome(Unknown, "head_changed")
			}
		}
		if d.input.Action == plan.PRRead {
			entry.Pin = root.Pin
		}
		completeEntry(root, entry, now, result)
		claim := root.Claims[d.claim]
		cached := cloneResult(result)
		claim.Result = &cached
		root.Claims[d.claim] = claim
	}); err != nil {
		return outcome(Unknown, ledgerUnavailable)
	}
	return result
}

func completeEntry(root *ledger.Root, entry *ledger.CallReceipt, now time.Time, result Result) {
	entry.Decision, entry.Reason = result.Decision, result.Reason
	entry.Used = root.Used
	entry.EndTime, _ = root.End(now)
	entry.FinishedAt = now
}

func auditAction(action string) string {
	switch action {
	case plan.PRRead, plan.ChecksList, "github.pr.merge":
		return action
	default:
		return "unrecognized"
	}
}

func outcome(decision, reason string) Result { return Result{Decision: decision, Reason: reason} }

func cloneResult(result Result) Result {
	if pr := result.PR; pr != nil {
		result.PR = &PR{Title: copyPtr(pr.Title), Draft: copyPtr(pr.Draft), Head: copyPtr(pr.Head)}
	}
	result.Checks = slices.Clone(result.Checks)
	for i, check := range result.Checks {
		result.Checks[i] = Check{Name: copyPtr(check.Name), Status: copyPtr(check.Status)}
	}
	return result
}

func copyPtr[T any](p *T) *T {
	if p == nil {
		return nil
	}
	value := *p
	return &value
}
