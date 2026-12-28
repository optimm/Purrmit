package plan

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"time"
)

// Preview identifies an immutable proposal and contains its permission diff.
// Plan.Deadline is the absolute UTC deadline to display alongside the diff.
type Preview struct {
	Version int
	Digest  string
	Plan    Plan
	Diff    []string
}

// VersionRef identifies a plan proposal by its version and digest.
type VersionRef struct {
	Version int
	Digest  string
}

type proposal struct {
	ref       VersionRef
	baseline  VersionRef
	plan      Plan
	createdAt time.Time
}

// Store tracks pending proposals and the last approved plan.
type Store struct {
	mu           sync.Mutex
	highWater    int
	proposals    map[int]*proposal
	lastApproved *proposal
}

func NewStore() *Store {
	return &Store{proposals: make(map[int]*proposal)}
}

// RestoreStore starts with no pending proposals and uses a verified prior plan
// as the baseline for new versions. highWater includes discarded proposals.
func RestoreStore(highWater int, last, baseline VersionRef, p Plan) (*Store, error) {
	if highWater < 0 || last.Version > highWater {
		return nil, errors.New("invalid proposal version high-water mark")
	}
	s := NewStore()
	s.highWater = highWater
	if last == (VersionRef{}) && baseline == (VersionRef{}) {
		return s, nil
	}
	if err := VerifyDigest(p, last.Version, baseline, last.Digest); err != nil {
		return nil, err
	}
	s.lastApproved = &proposal{ref: last, baseline: baseline, plan: canonicalPlan(p)}
	return s, nil
}

func (s *Store) Preview(p Plan, policy Policy, now time.Time) (Preview, error) {
	if err := Validate(p, policy); err != nil {
		return Preview{}, err
	}
	p = canonicalPlan(p)
	if err := validateWindow(p, now); err != nil {
		return Preview{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.highWater == math.MaxInt {
		return Preview{}, errors.New("proposal versions are exhausted")
	}
	version := s.highWater + 1
	var baseline VersionRef
	var previous *Plan
	if s.lastApproved != nil {
		baseline = s.lastApproved.ref
		previous = &s.lastApproved.plan
	}
	digest, err := proposalDigest(version, baseline, p)
	if err != nil {
		return Preview{}, err
	}
	if s.proposals == nil {
		s.proposals = make(map[int]*proposal)
	}
	for id, pending := range s.proposals {
		if !now.Before(pending.plan.Deadline) {
			delete(s.proposals, id)
		}
	}
	s.highWater = version
	candidate := &proposal{
		ref:       VersionRef{Version: version, Digest: digest},
		baseline:  baseline,
		plan:      p,
		createdAt: now.UTC(),
	}
	s.proposals[version] = candidate
	return candidate.preview(previous), nil
}

func (p *proposal) preview(previous *Plan) Preview {
	return Preview{
		Version: p.ref.Version,
		Digest:  p.ref.Digest,
		Plan:    p.plan.Clone(),
		Diff:    permissionDiff(previous, p.plan),
	}
}

// Pending returns up to limit live previews in descending version order.
func (s *Store) Pending(current Policy, now time.Time, limit int) ([]Preview, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	versions := make([]int, 0, len(s.proposals))
	for version, candidate := range s.proposals {
		if _, err := s.pending(version, candidate.ref.Digest, current.Human, current, now); err == nil &&
			Validate(candidate.plan, current) == nil && validateWindow(candidate.plan, now) == nil {
			versions = append(versions, version)
		}
	}
	slices.Sort(versions)
	slices.Reverse(versions)
	count := min(len(versions), max(limit, 0))
	previews := make([]Preview, 0, count)
	var previous *Plan
	if s.lastApproved != nil {
		previous = &s.lastApproved.plan
	}
	for _, version := range versions[:count] {
		previews = append(previews, s.proposals[version].preview(previous))
	}
	return previews, count < len(versions)
}

// Approve accepts the exact live proposal reviewed by the verified human.
func (s *Store) Approve(version int, digest, human string, current Policy, now time.Time) (Approval, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	candidate, err := s.pending(version, digest, human, current, now)
	if err != nil {
		return Approval{}, err
	}
	if err := Validate(candidate.plan, current); err != nil {
		return Approval{}, fmt.Errorf("current policy no longer permits the preview: %w", err)
	}
	if err := validateWindow(candidate.plan, now); err != nil {
		return Approval{}, err
	}

	s.lastApproved = candidate
	clear(s.proposals)
	return Approval{state: &approvalState{
		ref: candidate.ref, baseline: candidate.baseline, plan: candidate.plan, human: human, approvedAt: now.UTC(),
	}}, nil
}

// Reject closes a pending proposal without changing the approved baseline.
func (s *Store) Reject(version int, digest, human string, current Policy, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.pending(version, digest, human, current, now)
	if err != nil {
		return err
	}
	delete(s.proposals, version)
	return nil
}

func (s *Store) pending(version int, digest, human string, current Policy, now time.Time) (*proposal, error) {
	candidate, ok := s.proposals[version]
	if !ok || candidate.ref.Digest != digest {
		return nil, errors.New("proposal version or digest did not match")
	}
	if human != candidate.plan.Creator || human != current.Human {
		return nil, errors.New("proposal decision requires the verified plan creator")
	}
	if !validDeadline(now) || now.Before(candidate.createdAt) || !now.Before(candidate.plan.Deadline) {
		return nil, errors.New("proposal is outside its approval window")
	}
	var baseline VersionRef
	if s.lastApproved != nil {
		baseline = s.lastApproved.ref
	}
	if candidate.baseline != baseline {
		return nil, errors.New("proposal baseline is stale; preview the plan again")
	}
	return candidate, nil
}

// Approval is an opaque, single-use authorization for issuing one root grant.
// Copies share consumption state.
type Approval struct {
	state *approvalState
}

type approvalState struct {
	mu         sync.Mutex
	ref        VersionRef
	baseline   VersionRef
	plan       Plan
	human      string
	approvedAt time.Time
	consumed   bool
}

// Baseline returns the previously approved proposal used for the reviewed diff.
func (a Approval) Baseline() VersionRef {
	if a.state == nil {
		return VersionRef{}
	}
	return a.state.baseline
}

// ApprovedAt returns the time the verified human approved the proposal.
func (a Approval) ApprovedAt() time.Time {
	if a.state == nil {
		return time.Time{}
	}
	return a.state.approvedAt
}

func (a Approval) Consume(now time.Time) (Plan, int, string, string, error) {
	if a.state == nil {
		return Plan{}, 0, "", "", errors.New("approval is missing")
	}
	state := a.state
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.consumed {
		return Plan{}, 0, "", "", errors.New("approval has already been consumed")
	}
	if !validDeadline(now) || now.Before(state.approvedAt) || !now.Before(state.plan.Deadline) {
		return Plan{}, 0, "", "", errors.New("approval is outside its issuance window")
	}
	state.consumed = true
	return state.plan.Clone(), state.ref.Version, state.ref.Digest, state.human, nil
}

func validateWindow(p Plan, now time.Time) error {
	now = now.UTC()
	if !validDeadline(now) || !p.Deadline.After(now) || p.Deadline.After(now.Add(p.Duration)) {
		return errors.New("plan deadline must be within the requested duration from now")
	}
	return nil
}

// VerifyDigest checks that the digest binds the canonical plan, version, and
// reviewed baseline. The zero baseline represents a first approval.
func VerifyDigest(p Plan, version int, baseline VersionRef, digest string) error {
	if version <= 0 {
		return errors.New("invalid proposal version")
	}
	if baseline != (VersionRef{}) {
		if baseline.Version <= 0 || baseline.Version >= version {
			return errors.New("invalid baseline version")
		}
		if len(baseline.Digest) != 2*sha256.Size || baseline.Digest != strings.ToLower(baseline.Digest) {
			return errors.New("invalid baseline digest")
		}
		if _, err := hex.DecodeString(baseline.Digest); err != nil {
			return errors.New("invalid baseline digest")
		}
	}
	expected, err := proposalDigest(version, baseline, canonicalPlan(p))
	if err != nil {
		return err
	}
	if digest != expected {
		return errors.New("proposal digest did not match")
	}
	return nil
}

func proposalDigest(version int, baseline VersionRef, p Plan) (string, error) {
	payload, err := json.Marshal(struct {
		Version  int
		Baseline VersionRef
		Plan     Plan
	}{Version: version, Baseline: baseline, Plan: p})
	if err != nil {
		return "", fmt.Errorf("encode canonical plan: %w", err)
	}
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:]), nil
}

func canonicalPlan(p Plan) Plan {
	p = p.Clone()
	p.Deadline = p.Deadline.UTC()
	slices.SortFunc(p.Roles, func(a, b Role) int { return strings.Compare(a.ID, b.ID) })
	for i := range p.Roles {
		slices.Sort(p.Roles[i].Perform)
		slices.Sort(p.Roles[i].Delegate)
	}
	slices.SortFunc(p.Actions, func(a, b Action) int { return strings.Compare(a.Name, b.Name) })
	for i := range p.Actions {
		slices.Sort(p.Actions[i].Fields)
	}
	return p
}

// Clone returns a copy with independent role and action slices.
func (p Plan) Clone() Plan {
	p.Roles = cloneRoles(p.Roles)
	p.Actions = cloneActions(p.Actions)
	return p
}

func cloneRoles(roles []Role) []Role {
	roles = slices.Clone(roles)
	for i := range roles {
		roles[i].Perform = copyNames(roles[i].Perform)
		roles[i].Delegate = copyNames(roles[i].Delegate)
	}
	return roles
}

func cloneActions(actions []Action) []Action {
	actions = slices.Clone(actions)
	for i := range actions {
		actions[i].Fields = copyNames(actions[i].Fields)
	}
	return actions
}

func copyNames(names []string) []string {
	if len(names) == 0 {
		return nil
	}
	return slices.Clone(names)
}
