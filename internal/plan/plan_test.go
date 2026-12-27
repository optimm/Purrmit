package plan

import (
	"encoding/hex"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

var testNow = time.Date(2026, time.December, 18, 9, 0, 0, 0, time.UTC)

func testPlan() Plan {
	return Plan{
		Schema: "v1", Service: "github", Creator: "Sam",
		Resource: Resource{Repo: "acme/widget", PR: 42},
		Roles: []Role{
			{ID: Coordinator, Delegate: []string{PRRead, ChecksList}},
			{ID: PRReader, Parent: Coordinator, Perform: []string{PRRead}},
			{ID: CheckReader, Parent: Coordinator, Perform: []string{ChecksList}},
		},
		Actions: []Action{
			{Name: PRRead, Version: "v1", Fields: []string{"title", "head"}},
			{Name: ChecksList, Version: "v1", Fields: []string{"status"}},
		},
		Duration: 5 * time.Minute, Deadline: testNow.Add(5 * time.Minute), Cap: 2,
	}
}

func testPolicy() Policy {
	p := testPlan()
	return Policy{
		Human: p.Creator, Resource: p.Resource,
		HumanPerform:  []string{PRRead, ChecksList, "github.pr.merge"},
		HumanDelegate: []string{PRRead, ChecksList, "github.pr.merge"},
		Roles:         p.Roles,
		Actions: []Action{
			{Name: PRRead, Version: "v1", Fields: []string{"title", "head", "draft", "author"}},
			{Name: PRRead, Version: "v2", Fields: []string{"title"}},
			{Name: ChecksList, Version: "v1", Fields: []string{"name", "status"}},
		},
		MaxDuration: 10 * time.Minute, MaxCap: 6,
	}
}

func previewPlan(t *testing.T, store *Store, p Plan) Preview {
	t.Helper()
	preview, err := store.Preview(p, testPolicy(), testNow)
	if err != nil {
		t.Fatal(err)
	}
	return preview
}

func approvePlan(t *testing.T, store *Store, preview Preview) Approval {
	t.Helper()
	approval, err := store.Approve(preview.Version, preview.Digest, "Sam", testPolicy(), testNow)
	if err != nil {
		t.Fatal(err)
	}
	return approval
}

func TestValidateResolvesScopeWithinCurrentPolicy(t *testing.T) {
	p, policy := testPlan(), testPolicy()
	p.Creator, policy.Human = "Morgan-2", "Morgan-2"
	p.Roles[0].Delegate = []string{PRRead}
	p.Roles = p.Roles[:2]
	p.Actions = p.Actions[:1]
	p.Actions[0].Fields = []string{"title"}
	policy.Roles = append(policy.Roles, Role{ID: "extra-role", Perform: []string{"github.pr.merge"}})
	if err := Validate(p, policy); err != nil {
		t.Fatal(err)
	}
	store := NewStore()
	preview, err := store.Preview(p, policy, testNow)
	if err != nil {
		t.Fatal(err)
	}
	approval, err := store.Approve(preview.Version, preview.Digest, p.Creator, policy, testNow)
	if err != nil {
		t.Fatal(err)
	}
	_, _, _, human, err := approval.Consume(testNow)
	if err != nil || human != "Morgan-2" {
		t.Fatalf("consumed human = %q, error = %v", human, err)
	}
}

func TestDirectHumanPlanUsesPerformRights(t *testing.T) {
	p, policy := testPlan(), testPolicy()
	p.Roles = []Role{{ID: p.Creator, Perform: []string{PRRead, ChecksList}}}
	policy.HumanDelegate, policy.Roles = nil, nil
	if !IsHumanOnly(p) {
		t.Fatal("direct human plan was not recognized")
	}
	preview, err := NewStore().Preview(p, policy, testNow)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"+ direct human role Sam", "+ Sam performs github.pr.read", "+ Sam performs github.checks.list"} {
		if !slices.Contains(preview.Diff, line) {
			t.Errorf("missing %q in %q", line, preview.Diff)
		}
	}
	if preview.Digest == previewPlan(t, NewStore(), testPlan()).Digest {
		t.Fatal("direct human and agent approvals have the same digest")
	}
	for _, tt := range []struct {
		name   string
		change func(*Plan, *Policy)
	}{
		{"delegate rights only", func(_ *Plan, policy *Policy) {
			policy.HumanDelegate, policy.HumanPerform = policy.HumanPerform, nil
		}},
		{"other human", func(p *Plan, _ *Policy) { p.Roles[0].ID = "Chris" }},
		{"parent role", func(p *Plan, _ *Policy) { p.Roles[0].Parent = Coordinator }},
		{"human delegation", func(p *Plan, _ *Policy) { p.Roles[0].Delegate = []string{PRRead} }},
		{"mixed roles", func(p *Plan, policy *Policy) {
			policy.Roles, policy.HumanDelegate = testPolicy().Roles, []string{PRRead, ChecksList}
			p.Roles = append(p.Roles, policy.Roles...)
		}},
		{"checks alone", func(p *Plan, _ *Policy) {
			p.Roles[0].Perform, p.Actions = []string{ChecksList}, p.Actions[1:]
		}},
		{"unsupported action", func(p *Plan, policy *Policy) {
			p.Roles[0].Perform[0], p.Actions[0].Name = "github.pr.merge", "github.pr.merge"
			policy.Actions = append(policy.Actions, p.Actions[0])
		}},
		{"duplicate permission", func(p *Plan, _ *Policy) {
			p.Roles[0].Perform = append(p.Roles[0].Perform, PRRead)
		}},
		{"projection outside policy", func(_ *Plan, policy *Policy) { policy.Actions[0].Fields = []string{"head"} }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			candidate, current := p.Clone(), testPolicy()
			tt.change(&candidate, &current)
			if err := Validate(candidate, current); err == nil {
				t.Fatal("invalid direct human plan passed validation")
			}
		})
	}
}

func TestValidateRejectsMalformedOrOverbroadScope(t *testing.T) {
	tests := []struct {
		name   string
		change func(*Plan, *Policy)
	}{
		{"unknown schema", func(p *Plan, _ *Policy) { p.Schema = "v2" }},
		{"wrong service", func(p *Plan, _ *Policy) { p.Service = "another" }},
		{"human mismatch", func(p *Plan, _ *Policy) { p.Creator = "Morgan" }},
		{"empty human", func(p *Plan, policy *Policy) { p.Creator, policy.Human = "", "" }},
		{"agent posing as human", func(p *Plan, policy *Policy) { p.Creator, policy.Human = "PR-Reader", "PR-Reader" }},
		{"unsafe human", func(p *Plan, policy *Policy) { p.Creator, policy.Human = "A\nB", "A\nB" }},
		{"other PR", func(p *Plan, _ *Policy) { p.Resource.PR++ }},
		{"other repository", func(p *Plan, _ *Policy) { p.Resource.Repo = "acme/other" }},
		{"malformed repo", func(p *Plan, policy *Policy) { p.Resource.Repo, policy.Resource.Repo = "acme/..", "acme/.." }},
		{"missing deadline", func(p *Plan, _ *Policy) { p.Deadline = time.Time{} }},
		{"excess duration", func(p *Plan, policy *Policy) { p.Duration = policy.MaxDuration + time.Minute }},
		{"excess cap", func(p *Plan, policy *Policy) { p.Cap = policy.MaxCap + 1 }},
		{"no budget", func(p *Plan, _ *Policy) { p.Cap = 0 }},
		{"human can perform but cannot delegate", func(_ *Plan, policy *Policy) { policy.HumanDelegate = nil }},
		{"agent ceiling omitted", func(_ *Plan, policy *Policy) { policy.Roles = policy.Roles[:2] }},
		{"ambiguous role", func(p *Plan, _ *Policy) { p.Roles = append(p.Roles, p.Roles[0]) }},
		{"no root", func(p *Plan, _ *Policy) { p.Roles = p.Roles[1:] }},
		{"wrong parent", func(p *Plan, _ *Policy) { p.Roles[1].Parent = CheckReader }},
		{"coordinator read", func(p *Plan, policy *Policy) {
			p.Roles[0].Perform, policy.Roles[0].Perform = []string{PRRead}, []string{PRRead}
		}},
		{"unapproved actor", func(p *Plan, policy *Policy) {
			p.Roles[1].ID, policy.Roles[1].ID = "other-reader", "other-reader"
		}},
		{"child takes sibling action", func(p *Plan, policy *Policy) {
			p.Roles[1].Perform = []string{ChecksList}
			policy.Roles[1].Perform = []string{PRRead, ChecksList}
		}},
		{"child delegates", func(p *Plan, policy *Policy) {
			p.Roles[1].Delegate, policy.Roles[1].Delegate = []string{PRRead}, []string{PRRead}
		}},
		{"coordinator delegates a second action for one child", func(p *Plan, _ *Policy) {
			p.Roles = p.Roles[:2]
			p.Actions = p.Actions[:1]
		}},
		{"checks without a PR read to pin the head", func(p *Plan, _ *Policy) {
			p.Roles[0].Delegate = []string{ChecksList}
			p.Roles = []Role{p.Roles[0], p.Roles[2]}
			p.Actions = p.Actions[1:]
		}},
		{"unexpected contract version", func(p *Plan, _ *Policy) { p.Actions[0].Version = "v2" }},
		{"unsupported action", func(p *Plan, _ *Policy) { p.Actions[0].Name = "github.pr.merge" }},
		{"unsupported field even in broad policy", func(p *Plan, _ *Policy) { p.Actions[0].Fields = []string{"author"} }},
		{"removed field in current policy", func(_ *Plan, policy *Policy) { policy.Actions[0].Fields = []string{"head"} }},
		{"duplicate field", func(p *Plan, _ *Policy) { p.Actions[0].Fields = []string{"head", "head"} }},
		{"duplicate action", func(p *Plan, _ *Policy) { p.Actions[1] = p.Actions[0] }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, policy := testPlan(), testPolicy()
			tt.change(&p, &policy)
			if err := Validate(p, policy); err == nil {
				t.Fatal("invalid or excessive plan passed validation")
			}
		})
	}
}

func TestCanonicalPreviewAndExactDeadline(t *testing.T) {
	first := previewPlan(t, NewStore(), testPlan())
	p := testPlan()
	p.Roles[0].Perform = []string{}
	slices.Reverse(p.Roles[0].Delegate)
	slices.Reverse(p.Roles)
	slices.Reverse(p.Actions[0].Fields)
	slices.Reverse(p.Actions)
	p.Deadline = p.Deadline.In(time.FixedZone("UTC+5:30", 19800))
	reordered := previewPlan(t, NewStore(), p)
	if !reflect.DeepEqual(first, reordered) || reordered.Plan.Deadline.Location() != time.UTC {
		t.Fatalf("canonical preview differs between equivalent plans")
	}
	if digest, err := hex.DecodeString(first.Digest); err != nil || len(digest) != 32 {
		t.Fatalf("invalid SHA-256 digest %q", first.Digest)
	}
	p.Deadline = p.Deadline.Add(-time.Nanosecond)
	changedDeadline := previewPlan(t, NewStore(), p)
	if first.Digest == changedDeadline.Digest || !slices.Equal(first.Diff, changedDeadline.Diff) {
		t.Fatal("deadline must affect the digest and stay separate from the permission diff")
	}
	for _, deadline := range []time.Time{testNow, testNow.Add(5*time.Minute + time.Nanosecond)} {
		p.Deadline = deadline
		if _, err := NewStore().Preview(p, testPolicy(), testNow); err == nil {
			t.Fatalf("accepted invalid deadline %s", deadline)
		}
	}
}

func TestDiffAndDigestAgainstLastApprovedVersion(t *testing.T) {
	p := testPlan()
	approvedStore, unapprovedStore := NewStore(), NewStore()
	first := previewPlan(t, approvedStore, p)
	approvePlan(t, approvedStore, first)
	previewPlan(t, unapprovedStore, p)
	same := previewPlan(t, approvedStore, p)
	sameWithoutBaseline := previewPlan(t, unapprovedStore, p)
	if same.Version != sameWithoutBaseline.Version || same.Digest == sameWithoutBaseline.Digest {
		t.Fatal("digest must include the approved baseline")
	}
	if same.Digest == first.Digest || len(same.Diff) != 0 {
		t.Fatal("identical permissions must retain their diff while receiving a new digest")
	}

	p.Actions[0].Fields = []string{"head", "draft"}
	p.Actions[1].Fields = []string{"status", "name"}
	p.Duration = 10 * time.Minute
	p.Cap = 6
	changed := previewPlan(t, approvedStore, p)
	want := []string{
		"- response field github.pr.read.title",
		"+ response field github.checks.list.name",
		"+ response field github.pr.read.draft",
		"~ duration 5m0s -> 10m0s",
		"~ shared request cap 2 -> 6",
	}
	if !slices.Equal(changed.Diff, want) {
		t.Fatalf("diff = %q, want %q", changed.Diff, want)
	}
	slices.Reverse(p.Roles)
	slices.Reverse(p.Actions)
	if reordered := previewPlan(t, approvedStore, p); !slices.Equal(reordered.Diff, want) {
		t.Fatalf("permutation changed diff to %q", reordered.Diff)
	}
}

func TestApprovalDigestBindsPlanVersionAndBaseline(t *testing.T) {
	store := NewStore()
	p := testPlan()
	first := previewPlan(t, store, p)
	initial := approvePlan(t, store, first)
	if initial.Baseline() != (VersionRef{}) || (Approval{}).Baseline() != (VersionRef{}) {
		t.Fatal("expected an empty baseline before the first approval")
	}
	if err := VerifyDigest(p, first.Version, initial.Baseline(), first.Digest); err != nil {
		t.Fatal(err)
	}

	unreviewed := previewPlan(t, store, p)
	p.Cap++
	next := previewPlan(t, store, p)
	approval := approvePlan(t, store, next)
	want := VersionRef{Version: first.Version, Digest: first.Digest}
	approved, version, digest, _, err := approval.Consume(testNow)
	if err != nil || approval.Baseline() != want {
		t.Fatalf("consumed approval has baseline %+v, want %+v, error = %v", approval.Baseline(), want, err)
	}
	if err := VerifyDigest(approved, version, approval.Baseline(), digest); err != nil {
		t.Fatal(err)
	}
	slices.Reverse(p.Roles)
	slices.Reverse(p.Actions)
	if err := VerifyDigest(p, version, want, digest); err != nil {
		t.Fatalf("equivalent plan reordered: %v", err)
	}
	for _, tc := range []struct {
		name     string
		plan     Plan
		version  int
		baseline VersionRef
		digest   string
	}{
		{"changed scope", testPlan(), version, want, digest},
		{"changed version", p, version + 1, want, digest},
		{"missing baseline", p, version, VersionRef{}, digest},
		{"different baseline version", p, version, VersionRef{Version: unreviewed.Version, Digest: first.Digest}, digest},
		{"different baseline digest", p, version, VersionRef{Version: first.Version, Digest: unreviewed.Digest}, digest},
		{"different proposal digest", p, version, want, unreviewed.Digest},
		{"uppercase proposal digest", p, version, want, strings.ToUpper(digest)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := VerifyDigest(tc.plan, tc.version, tc.baseline, tc.digest); err == nil {
				t.Fatal("accepted changed approval proof")
			}
		})
	}
}

func TestVerifyDigestRejectsInvalidVersionReferences(t *testing.T) {
	p := canonicalPlan(testPlan())
	validDigest := strings.Repeat("a", 64)
	for _, tc := range []struct {
		name     string
		version  int
		baseline VersionRef
	}{
		{"zero proposal version", 0, VersionRef{}},
		{"negative proposal version", -1, VersionRef{}},
		{"zero baseline version with digest", 2, VersionRef{Digest: validDigest}},
		{"negative baseline version", 2, VersionRef{Version: -1, Digest: validDigest}},
		{"same baseline version", 2, VersionRef{Version: 2, Digest: validDigest}},
		{"future baseline version", 2, VersionRef{Version: 3, Digest: validDigest}},
		{"missing baseline digest", 2, VersionRef{Version: 1}},
		{"short baseline digest", 2, VersionRef{Version: 1, Digest: validDigest[:62]}},
		{"uppercase baseline digest", 2, VersionRef{Version: 1, Digest: strings.ToUpper(validDigest)}},
		{"nonhex baseline digest", 2, VersionRef{Version: 1, Digest: strings.Repeat("g", 64)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			digest, err := proposalDigest(tc.version, tc.baseline, p)
			if err != nil {
				t.Fatal(err)
			}
			if err := VerifyDigest(p, tc.version, tc.baseline, digest); err == nil {
				t.Fatal("accepted matching hash for invalid approval reference")
			}
		})
	}
}

func TestApprovalChecksExactPreviewAndCurrentPolicy(t *testing.T) {
	store := NewStore()
	p := testPlan()
	first := previewPlan(t, store, p)
	later := previewPlan(t, store, p)
	if _, err := store.Approve(first.Version, later.Digest, "Sam", testPolicy(), testNow); err == nil {
		t.Fatal("accepted a digest belonging to a different version")
	}
	if _, err := store.Approve(first.Version, first.Digest, Coordinator, testPolicy(), testNow); err == nil {
		t.Fatal("accepted an agent approval")
	}
	narrowed := testPolicy()
	narrowed.Actions[0].Fields = []string{"head"}
	if _, err := store.Approve(first.Version, first.Digest, "Sam", narrowed, testNow); err == nil {
		t.Fatal("approved a plan after current policy removed a field")
	}
	for _, now := range []time.Time{testNow.Add(-time.Nanosecond), p.Deadline} {
		if _, err := store.Approve(first.Version, first.Digest, "Sam", testPolicy(), now); err == nil {
			t.Fatalf("approved outside the time window at %s", now)
		}
	}

	approvePlan(t, store, first)
	if _, err := store.Approve(first.Version, first.Digest, "Sam", testPolicy(), testNow); err == nil {
		t.Fatal("replayed an already approved proposal")
	}
	if _, err := store.Approve(later.Version, later.Digest, "Sam", testPolicy(), testNow); err == nil {
		t.Fatal("approved against a stale baseline")
	}
	fresh := previewPlan(t, store, p)
	if err := store.Reject(fresh.Version, fresh.Digest, "Sam", testPolicy(), testNow); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Approve(fresh.Version, fresh.Digest, "Sam", testPolicy(), testNow); err == nil {
		t.Fatal("approved a rejected proposal")
	}
}

func TestApprovalOwnsImmutableScope(t *testing.T) {
	store := NewStore()
	p := testPlan()
	preview := previewPlan(t, store, p)
	want := canonicalPlan(p)
	p.Roles[0].Delegate[0] = "github.pr.merge"
	p.Actions[0].Fields[0] = "author"
	preview.Plan.Roles[0].Perform[0] = "github.pr.merge"
	preview.Plan.Actions[0].Fields[0] = "author"
	preview.Diff[0] = "tampered"
	approval := approvePlan(t, store, preview)
	if !(Approval{}).ApprovedAt().IsZero() || !approval.ApprovedAt().Equal(testNow) {
		t.Fatalf("incorrect approval timestamp %s", approval.ApprovedAt())
	}
	if _, _, _, _, err := (Approval{}).Consume(testNow); err == nil {
		t.Fatal("consumed an empty approval")
	}
	if _, _, _, _, err := approval.Consume(want.Deadline); err == nil {
		t.Fatal("consumed an expired approval")
	}
	approved, version, digest, actor, err := approval.Consume(testNow)
	if err != nil || version != preview.Version || digest != preview.Digest ||
		actor != "Sam" || !reflect.DeepEqual(approved, want) {
		t.Fatalf("returned changed approval contents, err = %v", err)
	}
	approved.Roles[0].Perform[0] = "github.pr.merge"
	approved.Actions[0].Fields[0] = "author"
	if subsequent := previewPlan(t, store, testPlan()); len(subsequent.Diff) != 0 {
		t.Fatalf("mutating consumed plan changed the baseline diff %q", subsequent.Diff)
	}
}

func TestConcurrentApprovalAndConsumptionCommitOnce(t *testing.T) {
	store := NewStore()
	first := previewPlan(t, store, testPlan())
	second := previewPlan(t, store, testPlan())
	var wg sync.WaitGroup
	winners := make(chan Approval, 2)
	wg.Add(2)
	for _, preview := range []Preview{first, second} {
		go func() {
			defer wg.Done()
			approval, err := store.Approve(preview.Version, preview.Digest, "Sam", testPolicy(), testNow)
			if err == nil {
				winners <- approval
			}
		}()
	}
	wg.Wait()
	if len(winners) != 1 {
		t.Fatalf("concurrent approvals succeeded %d times, want 1", len(winners))
	}
	approval := <-winners

	const consumers = 8
	consumed := make(chan struct{}, consumers)
	wg.Add(consumers)
	for range consumers {
		approvalCopy := approval
		go func() {
			defer wg.Done()
			if _, _, _, _, err := approvalCopy.Consume(testNow); err == nil {
				consumed <- struct{}{}
			}
		}()
	}
	wg.Wait()
	if len(consumed) != 1 {
		t.Fatalf("concurrent consumption succeeded %d times, want 1", len(consumed))
	}
}
