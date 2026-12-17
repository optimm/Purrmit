package ledger

import (
	"sync"
	"time"

	"agent-security/internal/plan"
)

// Memory serializes changes to the single V0 root and its call history.
type Memory struct {
	mu    sync.Mutex
	state State
}

func NewMemory() *Memory { return &Memory{} }

// Transaction gives fn exclusive access to state. References to state must
// stay inside fn, and fn must return before dispatching any upstream request.
func (m *Memory) Transaction(fn func(*State)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	fn(&m.state)
}

type State struct {
	Root  *Root
	Calls []CallReceipt
}

type Root struct {
	ID        string
	Version   int
	Digest    string
	Approver  string
	Plan      plan.Plan
	RevokedAt *time.Time
	Pin       string
	Used      int
	Grants    map[string]Grant
	Claims    map[CallKey]Claim
}

type Grant struct {
	ID       string
	ParentID string
}

type CallKey struct {
	ActorID string
	Key     string
}

type Claim struct {
	Digest [32]byte
	Result *Result
}

// Result contains only projected data eligible for agent release.
type Result struct {
	Decision string
	Reason   string
	PR       *PR
	Checks   []Check
}

type PR struct {
	Title *string
	Draft *bool
	Head  *string
}

type Check struct {
	Name   *string
	Status *string
}

type Receipt struct {
	Version     int
	Digest      string
	RootGrantID string
	Approver    string
	Resource    plan.Resource
	Pin         string
	Used        int
	Cap         int
	ExpiresAt   time.Time
	EndTime     time.Time
	EndReason   string
	Calls       []CallReceipt
}

type CallReceipt struct {
	ActorID    string
	GrantID    string
	Action     string
	Resource   plan.Resource
	Pin        string
	Decision   string
	Reason     string
	Attempts   []Attempt
	Used       int
	EndTime    time.Time
	FinishedAt time.Time
	Suppressed bool
	Replay     bool
}

type Attempt struct {
	Page       int
	Outcome    string
	ReservedAt time.Time
	FinishedAt time.Time
}

// End reports the current grant status and its effective end time.
func (r *Root) End(now time.Time) (time.Time, string) {
	if r.RevokedAt != nil {
		return *r.RevokedAt, "revoked"
	}
	if !now.Before(r.Plan.Deadline) {
		return r.Plan.Deadline, "expired"
	}
	return r.Plan.Deadline, "active"
}

func (m *Memory) Receipt(now func() time.Time) Receipt {
	var snapshot Receipt
	m.Transaction(func(state *State) {
		root := state.Root
		if root == nil {
			return
		}
		end, reason := root.End(now())
		snapshot = Receipt{
			Version: root.Version, Digest: root.Digest, RootGrantID: root.ID,
			Approver: root.Approver, Resource: root.Plan.Resource, Pin: root.Pin,
			Used: root.Used, Cap: root.Plan.Cap, ExpiresAt: root.Plan.Deadline,
			EndTime: end, EndReason: reason, Calls: make([]CallReceipt, len(state.Calls)),
		}
		for i, call := range state.Calls {
			call.Attempts = append([]Attempt(nil), call.Attempts...)
			snapshot.Calls[i] = call
		}
	})
	return snapshot
}
