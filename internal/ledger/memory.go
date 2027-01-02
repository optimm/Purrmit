package ledger

import (
	"sync"
	"time"

	"github.com/optimm/Purrmit/internal/plan"
)

// Store serializes authorization, reservation, and result release. References
// to State must stay inside the callback. A caller may act on a transaction's
// decisions only after Transaction succeeds.
type Store interface {
	Transaction(func(*State)) error
	Receipt(func() time.Time) (Receipt, error)
}

// Memory serializes changes to the single V0 root and its call history.
type Memory struct {
	mu    sync.Mutex
	state State
}

var _ Store = (*Memory)(nil)

func NewMemory() *Memory { return &Memory{} }

// Transaction gives fn exclusive access to state. References to state must
// stay inside fn, and fn must return before dispatching any upstream request.
func (m *Memory) Transaction(fn func(*State)) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	fn(&m.state)
	return nil
}

type State struct {
	Root  *Root
	Calls []CallReceipt
}

type Root struct {
	ID          string
	Version     int
	Digest      string
	Baseline    plan.VersionRef
	Approver    string
	ApprovedAt  time.Time
	Plan        plan.Plan
	RevokedAt   *time.Time
	RuntimeUsed bool
	Pin         string
	Used        int
	Grants      map[string]Grant
	Claims      map[CallKey]Claim
}

type Grant struct {
	ID       string
	ParentID string
}

type CallKey struct {
	ActorID string
	// Key is the lower-case hex SHA-256 digest of the actor's idempotency key.
	Key string
}

type Claim struct {
	Digest [32]byte
	Result *Result
}

// Result contains only projected data eligible for release to the caller.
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
	Baseline    plan.VersionRef
	RootGrantID string
	Approver    string
	ApprovedAt  time.Time
	Resource    plan.Resource
	Pin         string
	Used        int
	Cap         int
	ExpiresAt   time.Time
	EndTime     time.Time
	EndReason   string
	RuntimeUsed bool `json:"-"`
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
	Reason     string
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

func (m *Memory) Receipt(now func() time.Time) (Receipt, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state.Receipt(now), nil
}

// Receipt returns an independent audit snapshot. The caller must serialize
// access to State while taking the snapshot.
func (s *State) Receipt(now func() time.Time) Receipt {
	root := s.Root
	if root == nil {
		return Receipt{}
	}
	end, reason := root.End(now())
	snapshot := Receipt{
		Version: root.Version, Digest: root.Digest, Baseline: root.Baseline, RootGrantID: root.ID,
		Approver: root.Approver, ApprovedAt: root.ApprovedAt, Resource: root.Plan.Resource, Pin: root.Pin,
		Used: root.Used, Cap: root.Plan.Cap, ExpiresAt: root.Plan.Deadline,
		EndTime: end, EndReason: reason, RuntimeUsed: root.RuntimeUsed, Calls: make([]CallReceipt, len(s.Calls)),
	}
	for i, call := range s.Calls {
		call.Attempts = append([]Attempt(nil), call.Attempts...)
		snapshot.Calls[i] = call
	}
	return snapshot
}
