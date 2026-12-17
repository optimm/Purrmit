package broker

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"agent-security/internal/github"
	"agent-security/internal/ledger"
	"agent-security/internal/plan"
)

type Broker struct {
	ledger  *ledger.Memory
	adapter github.Adapter
	policy  func() plan.Policy
	now     func() time.Time
}

func New(memory *ledger.Memory, adapter github.Adapter, currentPolicy func() plan.Policy, now func() time.Time) *Broker {
	return &Broker{ledger: memory, adapter: adapter, policy: currentPolicy, now: now}
}

// Session is an opaque binding held by the trusted launcher on behalf of the
// verified runtime. The caller's action inputs carry no identity or grant ID.
type Session struct {
	broker  *Broker
	actorID string
	grantID string
}

// Issue consumes an approval and binds the coordinator's launcher session.
func (b *Broker) Issue(approval plan.Approval) (Session, error) {
	var session Session
	var err error
	b.ledger.Transaction(func(state *ledger.State) {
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
		grant := ledger.Grant{ID: id + "-" + plan.Coordinator, ParentID: id}
		state.Root = &ledger.Root{
			ID: id, Version: version, Digest: digest, Approver: approver, Plan: p,
			Grants: map[string]ledger.Grant{plan.Coordinator: grant},
			Claims: make(map[ledger.CallKey]ledger.Claim),
		}
		session = Session{broker: b, actorID: plan.Coordinator, grantID: grant.ID}
	})
	return session, err
}

// Delegate binds one approved child role to its launcher session.
func (b *Broker) Delegate(coordinator Session, childRole string) (Session, error) {
	var child Session
	var err error
	b.ledger.Transaction(func(state *ledger.State) {
		if reason := b.access(state.Root, coordinator, b.now()); reason != "" {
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
		child = Session{broker: b, actorID: childRole, grantID: grant.ID}
	})
	return child, err
}

// Revoke accepts the verified human identity from the trusted control path.
func (b *Broker) Revoke(human string) error {
	var err error
	b.ledger.Transaction(func(state *ledger.State) {
		root := state.Root
		if root == nil || human != root.Approver {
			err = errors.New("revocation_not_allowed")
			return
		}
		now := b.now().UTC()
		if _, status := root.End(now); status == "active" {
			root.RevokedAt = &now
		}
	})
	return err
}

func (b *Broker) Receipt() ledger.Receipt { return b.ledger.Receipt(b.now) }

func (b *Broker) binding(root *ledger.Root, session Session) bool {
	if root == nil || session.broker != b {
		return false
	}
	grant, bound := root.Grants[session.actorID]
	coordinator, hasCoordinator := root.Grants[plan.Coordinator]
	if !bound || grant.ID != session.grantID || !hasCoordinator || coordinator.ParentID != root.ID {
		return false
	}
	return session.actorID == plan.Coordinator || grant.ParentID == coordinator.ID
}

func (b *Broker) access(root *ledger.Root, session Session, now time.Time) string {
	if !b.binding(root, session) {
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
