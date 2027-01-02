package broker

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/optimm/Purrmit/internal/github"
	"github.com/optimm/Purrmit/internal/ledger"
	"github.com/optimm/Purrmit/internal/plan"
)

type Broker struct {
	ledger  ledger.Store
	adapter github.Adapter
	policy  func() plan.Policy
	now     func() time.Time

	sessionMu sync.Mutex
	bound     map[string]struct{}
}

const ledgerUnavailable = "ledger_unavailable"

var errLedgerUnavailable = errors.New(ledgerUnavailable)

func New(store ledger.Store, adapter github.Adapter, currentPolicy func() plan.Policy, now func() time.Time) *Broker {
	return &Broker{
		ledger: store, adapter: adapter, policy: currentPolicy, now: now,
		bound: make(map[string]struct{}),
	}
}

// Session is an opaque binding established by the trusted launcher or human
// control path. The caller's action inputs carry no identity or grant ID.
type Session struct {
	broker     *Broker
	actorID    string
	grantID    string
	runtimeCtx context.Context
	closed     *atomic.Bool
}

func (b *Broker) session(role, grant string, runtimeCtx context.Context) Session {
	return Session{broker: b, actorID: role, grantID: grant, runtimeCtx: runtimeCtx, closed: &atomic.Bool{}}
}

// Close invalidates this stream binding, including all copies of it.
func (s Session) Close() {
	if s.closed != nil {
		s.closed.Store(true)
	}
}

// Issue consumes an approval and creates its grants. For an agent plan it
// binds the coordinator's launcher session. A human plan starts via StartHuman.
func (b *Broker) Issue(approval plan.Approval) (Session, error) {
	b.sessionMu.Lock()
	defer b.sessionMu.Unlock()

	var session Session
	var err error
	if storageErr := b.ledger.Transaction(func(state *ledger.State) {
		if state.Root != nil {
			err = errors.New("root_already_issued")
			return
		}
		now := b.now()
		p, version, digest, approver, consumeErr := approval.Consume(now)
		if consumeErr != nil {
			err = consumeErr
			return
		}
		if !now.Before(p.Deadline) {
			err = errors.New("expired")
			return
		}
		if b.policy == nil || plan.Validate(p, b.policy()) != nil || b.adapter == nil {
			err = errors.New("dispatch_unavailable")
			return
		}
		id := fmt.Sprintf("grant-%d", version)
		actor := plan.Coordinator
		humanOnly := plan.IsHumanOnly(p)
		if humanOnly {
			actor = p.Creator
		}
		grant := ledger.Grant{ID: id + "-" + actor, ParentID: id}
		state.Root = &ledger.Root{
			ID: id, Version: version, Digest: digest, Approver: approver,
			ApprovedAt: approval.ApprovedAt(), Baseline: approval.Baseline(), Plan: p,
			Grants: map[string]ledger.Grant{actor: grant},
			Claims: make(map[ledger.CallKey]ledger.Claim),
		}
		if !humanOnly {
			session = b.session(actor, grant.ID, nil)
		}
	}); storageErr != nil {
		return Session{}, errLedgerUnavailable
	}
	if err != nil {
		return Session{}, err
	}
	if session.actorID != "" {
		b.bound[session.actorID] = struct{}{}
	}
	return session, nil
}

// Delegate binds one approved child role to its launcher session.
func (b *Broker) Delegate(coordinator Session, childRole string) (Session, error) {
	b.sessionMu.Lock()
	defer b.sessionMu.Unlock()

	var child Session
	var err error
	if storageErr := b.ledger.Transaction(func(state *ledger.State) {
		if reason := b.sessionAccess(state.Root, coordinator, b.now()); reason != "" {
			err = errors.New(reason)
			return
		}
		root := state.Root
		role := findRole(root.Plan, plan.Coordinator)
		childProfile := findRole(root.Plan, childRole)
		if coordinator.actorID != plan.Coordinator || childProfile.Parent != plan.Coordinator ||
			len(childProfile.Perform) != 1 || !slices.Contains(role.Delegate, childProfile.Perform[0]) {
			err = errors.New("delegation_not_allowed")
			return
		}
		if _, exists := root.Grants[childRole]; exists {
			err = errors.New("child_already_bound")
			return
		}
		grant := ledger.Grant{ID: root.ID + "-" + childRole, ParentID: coordinator.grantID}
		root.Grants[childRole] = grant
		child = b.session(childRole, grant.ID, coordinator.runtimeCtx)
	}); storageErr != nil {
		return Session{}, errLedgerUnavailable
	}
	if err != nil {
		return Session{}, err
	}
	b.bound[child.actorID] = struct{}{}
	return child, nil
}

// Resume accepts the verified approver identity from the trusted control path
// and binds a previously issued role to its launcher in this broker.
func (b *Broker) Resume(human, role string) (Session, error) {
	return b.resume(human, role, nil, false)
}

// StartRun binds the coordinator under the trusted approver and consumes the
// root's single runtime launch before any launcher is invoked.
func (b *Broker) StartRun(ctx context.Context, human string) (Session, error) {
	if ctx == nil {
		return Session{}, errors.New("resume_not_allowed")
	}
	return b.resume(human, plan.Coordinator, ctx, false)
}

// StartHuman binds the verified creator to the direct grant and consumes its
// single execution before any upstream request is dispatched.
func (b *Broker) StartHuman(ctx context.Context, human string) (Session, error) {
	if ctx == nil {
		return Session{}, errors.New("resume_not_allowed")
	}
	return b.resume(human, human, ctx, true)
}

func (b *Broker) resume(human, role string, runtimeCtx context.Context, humanOnly bool) (Session, error) {
	b.sessionMu.Lock()
	defer b.sessionMu.Unlock()

	var session Session
	var err error
	if storageErr := b.ledger.Transaction(func(state *ledger.State) {
		root := state.Root
		if root == nil || human != root.Approver || human != root.Plan.Creator || plan.IsHumanOnly(root.Plan) != humanOnly {
			err = errors.New("resume_not_allowed")
			return
		}
		grant, issued := issuedGrant(root, role)
		if !issued {
			err = errors.New("invalid_identity")
			return
		}
		if reason := b.access(root, b.now()); reason != "" {
			err = errors.New(reason)
			return
		}
		if b.adapter == nil {
			err = errors.New("dispatch_unavailable")
			return
		}
		if _, bound := b.bound[role]; bound {
			err = errors.New("role_already_bound")
			return
		}
		if runtimeCtx != nil {
			if runtimeCtx.Err() != nil || root.RuntimeUsed {
				err = errors.New("resume_not_allowed")
				return
			}
			root.RuntimeUsed = true
		}
		session = b.session(role, grant.ID, runtimeCtx)
	}); storageErr != nil {
		return Session{}, errLedgerUnavailable
	}
	if err != nil {
		return Session{}, err
	}
	b.bound[session.actorID] = struct{}{}
	return session, nil
}

// Revoke accepts the verified human identity from the trusted control path.
func (b *Broker) Revoke(human string) error {
	var err error
	if storageErr := b.ledger.Transaction(func(state *ledger.State) {
		root := state.Root
		if root == nil || human != root.Approver {
			err = errors.New("revocation_not_allowed")
			return
		}
		now := b.now().UTC()
		if _, status := root.End(now); status == "active" {
			root.RevokedAt = &now
		}
	}); storageErr != nil {
		return errLedgerUnavailable
	}
	return err
}

func (b *Broker) Receipt() (ledger.Receipt, error) {
	receipt, err := b.ledger.Receipt(b.now)
	if err != nil {
		return ledger.Receipt{}, errLedgerUnavailable
	}
	return receipt, nil
}

func (b *Broker) binding(root *ledger.Root, session Session) bool {
	if session.broker != b {
		return false
	}
	grant, issued := issuedGrant(root, session.actorID)
	return issued && grant.ID == session.grantID
}

func issuedGrant(root *ledger.Root, role string) (ledger.Grant, bool) {
	if root == nil || root.ID == "" || findRole(root.Plan, role).ID == "" {
		return ledger.Grant{}, false
	}
	grant, bound := root.Grants[role]
	if plan.IsHumanOnly(root.Plan) {
		return grant, bound && role == root.Plan.Creator && len(root.Grants) == 1 &&
			grant.ID != "" && grant.ID != root.ID && grant.ParentID == root.ID
	}
	coordinator, hasCoordinator := root.Grants[plan.Coordinator]
	if !bound || grant.ID == "" || !hasCoordinator || coordinator.ID == "" || coordinator.ParentID != root.ID {
		return ledger.Grant{}, false
	}
	return grant, role == plan.Coordinator || (grant.ID != coordinator.ID && grant.ParentID == coordinator.ID)
}

func (b *Broker) sessionAccess(root *ledger.Root, session Session, now time.Time) string {
	if !b.binding(root, session) {
		return "invalid_identity"
	}
	if reason := b.access(root, now); reason != "" {
		return reason
	}
	if session.closed == nil || session.closed.Load() || (session.runtimeCtx != nil && session.runtimeCtx.Err() != nil) {
		return "invalid_identity"
	}
	return ""
}

func (b *Broker) access(root *ledger.Root, now time.Time) string {
	if root.ApprovedAt.IsZero() || now.Before(root.ApprovedAt) {
		return "invalid_identity"
	}
	if _, status := root.End(now); status != "active" {
		return status
	}
	if b.policy == nil || plan.Validate(root.Plan, b.policy()) != nil {
		return "policy_changed"
	}
	return ""
}

func findRole(p plan.Plan, id string) plan.Role {
	for _, role := range p.Roles {
		if role.ID == id {
			return role
		}
	}
	return plan.Role{}
}
