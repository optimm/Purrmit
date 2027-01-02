package demo

import (
	"bytes"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/optimm/Purrmit/internal/broker"
	"github.com/optimm/Purrmit/internal/github"
	"github.com/optimm/Purrmit/internal/ledger"
	"github.com/optimm/Purrmit/internal/plan"
)

const utcLayout = "2006-01-02 15:04 UTC"

// Run exercises the offline broker and writes the transcript after reconciling its receipt.
func Run(out io.Writer) error {
	return RunWithStore(out, ledger.NewMemory())
}

// RunWithStore runs the offline demonstration against an empty ledger.
func RunWithStore(out io.Writer, storage ledger.Store) error {
	current := policy()
	started := start()
	store := plan.NewStore()
	oldStart := started.Add(-10 * time.Minute)
	old, err := store.Preview(previous(), current, oldStart)
	if err != nil {
		return fmt.Errorf("preview previous plan: %w", err)
	}
	if _, err := store.Approve(old.Version, old.Digest, current.Human, current, oldStart); err != nil {
		return fmt.Errorf("approve previous plan: %w", err)
	}
	next, err := store.Preview(proposed(), current, started)
	if err != nil {
		return fmt.Errorf("preview repeat plan: %w", err)
	}
	approval, err := store.Approve(next.Version, next.Digest, current.Human, current, started)
	if err != nil {
		return fmt.Errorf("approve repeat plan: %w", err)
	}

	clock := started
	fake := &fakeGitHub{}
	b := broker.New(storage, fake, policy, func() time.Time { return clock })
	coordinator, err := b.Issue(approval)
	if err != nil {
		return fmt.Errorf("issue coordinator grant: %w", err)
	}
	prReader, err := b.Delegate(coordinator, plan.PRReader)
	if err != nil {
		return fmt.Errorf("delegate PR read: %w", err)
	}
	checkReader, err := b.Delegate(coordinator, plan.CheckReader)
	if err != nil {
		return fmt.Errorf("delegate checks list: %w", err)
	}

	resource := next.Plan.Resource
	calls := []demoCall{
		{session: prReader, actor: plan.PRReader, action: plan.PRRead, key: "read-pr", decision: broker.OK, reason: "allowed", attempts: 1},
		{session: checkReader, actor: plan.CheckReader, action: plan.ChecksList, key: "list-checks", decision: broker.OK, reason: "allowed", attempts: 2},
		{session: coordinator, actor: plan.Coordinator, action: "github.pr.merge", key: "merge-pr", decision: broker.Denied, reason: "action_not_allowed"},
		{session: prReader, actor: plan.PRReader, action: plan.PRRead, key: "read-revoked", decision: broker.Denied, reason: "revoked", revokeBefore: true},
		{session: checkReader, actor: plan.CheckReader, action: plan.ChecksList, key: "checks-revoked", decision: broker.Denied, reason: "revoked"},
	}

	revokedAt := started.Add(4 * time.Minute)
	results := make([]broker.Result, len(calls))
	for i, call := range calls {
		if call.revokeBefore {
			clock = revokedAt
			if err := b.Revoke(current.Human); err != nil {
				return fmt.Errorf("revoke root grant: %w", err)
			}
		}
		before := len(fake.Requests)
		result := b.Call(call.session, broker.Call{Action: call.action, Resource: resource, Key: call.key})
		results[i] = result
		if result.Decision != call.decision || result.Reason != call.reason || len(fake.Requests)-before != call.attempts {
			return fmt.Errorf("%s %s returned %s (%s) and made %d attempts, want %s (%s) and %d attempts",
				call.actor, call.action, result.Decision, result.Reason, len(fake.Requests)-before, call.decision, call.reason, call.attempts)
		}
		if result.Decision == broker.Denied && (result.PR != nil || len(result.Checks) != 0) {
			return fmt.Errorf("%s %s released data after denial", call.actor, call.action)
		}
	}

	receipt, err := b.Receipt()
	if err != nil {
		return fmt.Errorf("read demo receipt: %w", err)
	}
	if err := reconcile(receipt, next, current.Human, started, revokedAt, calls, fake.Requests); err != nil {
		return err
	}
	pr, checks := results[0].PR, results[1].Checks
	if pr == nil || pr.Title == nil || pr.Draft == nil || pr.Head == nil || *pr.Head != receipt.Pin {
		return fmt.Errorf("PR metadata did not include the pinned head, title, and draft state")
	}
	if len(checks) != 2 || checks[0].Name == nil || checks[0].Status == nil || checks[1].Name == nil || checks[1].Status == nil {
		return fmt.Errorf("expected two checks with names and statuses")
	}

	var transcript bytes.Buffer
	fmt.Fprintln(&transcript, "Purrmit offline demo")
	fmt.Fprintf(&transcript, "\nRepeat proposal for %s PR #%d\n", resource.Repo, resource.PR)
	for _, role := range next.Plan.Roles {
		if slices.Contains(role.Perform, plan.ChecksList) && !slices.ContainsFunc(old.Plan.Roles, func(previous plan.Role) bool {
			return previous.ID == role.ID
		}) {
			fmt.Fprintf(&transcript, "%s is adding %s to read check statuses for the pinned commit.\n", next.Plan.Creator, role.ID)
		}
	}
	fmt.Fprintf(&transcript, "Changes from approved plan v%d, which expired at %s\n", old.Version, old.Plan.Deadline.Format(utcLayout))
	for _, line := range next.Diff {
		fmt.Fprintf(&transcript, "  %s\n", line)
	}
	fmt.Fprintf(&transcript, "Proposed deadline %s\n", next.Plan.Deadline.Format(utcLayout))
	fmt.Fprintf(&transcript, "\n%s approved plan v%d until %s.\n", receipt.Approver, receipt.Version, receipt.ExpiresAt.Format(utcLayout))
	for _, role := range next.Plan.Roles {
		if len(role.Delegate) > 0 {
			fmt.Fprintf(&transcript, "  %s may delegate %s\n", role.ID, strings.Join(role.Delegate, ", "))
		}
		if len(role.Perform) > 0 {
			fmt.Fprintf(&transcript, "  %s may perform %s\n", role.ID, strings.Join(role.Perform, ", "))
		}
	}
	fmt.Fprintf(&transcript, "\nRead results\n  %s (draft %t)\n", *pr.Title, *pr.Draft)
	for _, check := range checks {
		fmt.Fprintf(&transcript, "  %s · %s\n", *check.Name, *check.Status)
	}

	fmt.Fprintf(&transcript, "\nReceipt for %s · %s PR #%d\n", receipt.RootGrantID, resource.Repo, resource.PR)
	fmt.Fprintf(&transcript, "Plan digest %s\n", receipt.Digest)
	fmt.Fprintf(&transcript, "Pinned head %s\n", receipt.Pin)
	for i, call := range receipt.Calls {
		if calls[i].revokeBefore {
			fmt.Fprintf(&transcript, "  %s revoked the root grant at %s, ending access.\n", receipt.Approver, receipt.EndTime.Format(utcLayout))
		}
		attempts := len(call.Attempts)
		unit := "attempts"
		if attempts == 1 {
			unit = "attempt"
		}
		fmt.Fprintf(&transcript, "  %s · %s · %s · %d %s\n", call.ActorID, call.Action, explain(call), attempts, unit)
	}
	fmt.Fprintf(&transcript, "Shared usage %d of %d upstream requests\n", receipt.Used, receipt.Cap)

	if _, err := transcript.WriteTo(out); err != nil {
		return fmt.Errorf("write demo transcript: %w", err)
	}
	return nil
}

type demoCall struct {
	session      broker.Session
	actor        string
	action       string
	key          string
	decision     string
	reason       string
	attempts     int
	revokeBefore bool
}

func reconcile(receipt ledger.Receipt, next plan.Preview, approver string, approvedAt, revokedAt time.Time, calls []demoCall, requests []github.Request) error {
	if receipt.Version != next.Version || receipt.Digest != next.Digest || receipt.Approver != approver ||
		receipt.RootGrantID == "" || receipt.Resource != next.Plan.Resource || receipt.Pin != pinnedHead ||
		receipt.Cap != next.Plan.Cap || !receipt.ApprovedAt.Equal(approvedAt) || !receipt.ExpiresAt.Equal(next.Plan.Deadline) {
		return fmt.Errorf("receipt does not match the approved plan and pinned head")
	}
	if receipt.EndReason != "revoked" || !receipt.EndTime.Equal(revokedAt) {
		return fmt.Errorf("receipt does not record the scheduled root revocation")
	}
	if len(receipt.Calls) != len(calls) || receipt.Used != len(requests) {
		return fmt.Errorf("receipt call or attempt totals do not match the demo")
	}
	used := 0
	for i, call := range receipt.Calls {
		want := calls[i]
		if call.ActorID != want.actor || call.GrantID == "" || call.Action != want.action || call.Resource != receipt.Resource ||
			call.Pin != receipt.Pin || call.Decision != want.decision || call.Reason != want.reason || len(call.Attempts) != want.attempts {
			return fmt.Errorf("receipt does not match call %d (%s %s)", i+1, want.actor, want.action)
		}
		head := ""
		if call.Action == plan.ChecksList {
			head = receipt.Pin
		}
		for page, attempt := range call.Attempts {
			request := github.Request{Action: call.Action, Resource: call.Resource, Head: head, Page: page + 1}
			if used >= len(requests) || requests[used] != request || attempt.Page != request.Page || attempt.Outcome != "response" {
				return fmt.Errorf("receipt attempt %d does not match the recorded upstream request", used+1)
			}
			used++
		}
		if call.Used != used {
			return fmt.Errorf("receipt shared usage does not match call %d", i+1)
		}
	}
	if used != receipt.Used {
		return fmt.Errorf("receipt attempt totals do not match shared usage")
	}
	return nil
}

func explain(call ledger.CallReceipt) string {
	switch call.Reason {
	case "allowed":
		return "allowed"
	case "action_not_allowed":
		return "denied (action outside grant)"
	case "revoked":
		return "denied (root grant revoked)"
	default:
		return call.Decision + " (" + call.Reason + ")"
	}
}
