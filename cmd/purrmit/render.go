package main

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/optimm/Purrmit/internal/control"
	"github.com/optimm/Purrmit/internal/github"
	"github.com/optimm/Purrmit/internal/ledger"
	"github.com/optimm/Purrmit/internal/plan"
)

func printResponse(out io.Writer, stateArg string, request control.Request, response control.Response) error {
	var output strings.Builder
	switch request.Op {
	case control.OpPreview:
		if response.Preview == nil {
			return errors.New("broker did not return a plan preview")
		}
		if response.Preview.Version <= 0 || !validDigest(response.Preview.Digest) {
			return errors.New("broker returned an invalid preview version or digest")
		}
		formatPreview(&output, *response.Preview, response.GitHubApp)
		formatDecisionCommands(&output, stateArg, *response.Preview)
	case control.OpRead:
		if response.Receipt == nil || response.Receipt.RootGrantID == "" || response.Receipt.RootGrantID != request.GrantID {
			return errors.New("broker did not return the requested grant receipt")
		}
		formatReceipt(&output, *response.Receipt, response.GitHubApp)
		if response.Read == nil || response.Read.PR == nil {
			if _, err := io.WriteString(out, output.String()); err != nil {
				return err
			}
			return errors.New("human read failed")
		}
		formatHumanRead(&output, *response.Read)
	case control.OpApprove, control.OpRun, control.OpRevoke, control.OpReceipt:
		if response.Receipt == nil || response.Receipt.RootGrantID == "" {
			return errors.New("broker did not return a grant receipt")
		}
		if request.Op == control.OpRun && response.Run == nil {
			return errors.New("broker did not return a runtime status")
		}
		formatReceipt(&output, *response.Receipt, response.GitHubApp)
		if response.Run != nil {
			fmt.Fprintf(&output, "\nRuntime %q", response.Run.State)
			if response.Run.Reason != "" {
				fmt.Fprintf(&output, " (%q)", response.Run.Reason)
			}
			fmt.Fprintln(&output)
			for _, role := range response.Run.Roles {
				fmt.Fprintf(&output, "  Verified role %q\n", role)
			}
			if response.Run.State == "needs_approval" {
				preview := response.Run.Preview
				if preview == nil || preview.Version <= 0 || !validDigest(preview.Digest) {
					return errors.New("broker did not return a valid runtime plan preview")
				}
				fmt.Fprintln(&output)
				formatPreview(&output, *preview, response.GitHubApp)
				formatDecisionCommands(&output, stateArg, *preview)
			}
		}
	case control.OpReject:
		if response.Rejected != request.Version {
			return errors.New("broker did not confirm rejection of the requested version")
		}
		fmt.Fprintf(&output, "Rejected plan version %d\n", response.Rejected)
	default:
		return fmt.Errorf("unexpected response operation %q", request.Op)
	}
	_, err := io.WriteString(out, output.String())
	return err
}

func formatDecisionCommands(output *strings.Builder, stateArg string, preview plan.Preview) {
	command := "purrmit"
	if stateArg != "" {
		if !utf8.ValidString(stateArg) || strings.ContainsFunc(stateArg, func(r rune) bool { return !unicode.IsPrint(r) }) {
			fmt.Fprintln(output, "\nAfter review, use plan approve or plan reject with the same --state argument and the version and digest above.")
			return
		}
		command += " --state '" + strings.ReplaceAll(stateArg, "'", "'\\''") + "'"
	}
	fmt.Fprintln(output, "\nAfter review, choose one decision")
	fmt.Fprintf(output, "  %s plan approve %d --digest %s\n", command, preview.Version, preview.Digest)
	fmt.Fprintf(output, "  %s plan reject %d --digest %s\n", command, preview.Version, preview.Digest)
}

func upstreamDescription(app *github.AppConfig) string {
	if app == nil {
		return "GitHub mode is offline fixture."
	}
	return fmt.Sprintf("GitHub mode is live GitHub App (App ID %d, installation ID %d, repository ID %d).", app.AppID, app.InstallationID, app.RepositoryID)
}

func formatPreview(output *strings.Builder, preview plan.Preview, app *github.AppConfig) {
	p := preview.Plan
	fmt.Fprintf(output, "Plan version %d for %s PR #%d\n", preview.Version, p.Resource.Repo, p.Resource.PR)
	fmt.Fprintln(output, upstreamDescription(app))
	if plan.IsHumanOnly(p) {
		fmt.Fprintln(output, "Human-only plan | use grant read after approval")
	}
	fmt.Fprintf(output, "Requested by %s\n", p.Creator)
	fmt.Fprintf(output, "Deadline %s (%s from preview)\n", formatTime(p.Deadline), p.Duration)
	fmt.Fprintf(output, "Shared request cap %d upstream requests\n", p.Cap)
	fmt.Fprintf(output, "SHA-256 digest %s\n", preview.Digest)

	fmt.Fprintln(output, "\nPermission diff")
	if len(preview.Diff) == 0 {
		fmt.Fprintln(output, "  No permission changes")
	}
	for _, change := range preview.Diff {
		fmt.Fprintf(output, "  %s\n", change)
	}

	fmt.Fprintln(output, "\nEffective roles")
	for _, role := range p.Roles {
		fmt.Fprintf(output, "  %s", role.ID)
		if role.Parent != "" {
			fmt.Fprintf(output, " (parent %s)", role.Parent)
		}
		fmt.Fprintf(output, " | perform %s | delegate %s\n", scopeText(role.Perform), scopeText(role.Delegate))
	}
	fmt.Fprintln(output, "\nAllowed response fields")
	for _, action := range p.Actions {
		fmt.Fprintf(output, "  %s (%s) | %s\n", action.Name, action.Version, scopeText(action.Fields))
	}
}

func formatHumanRead(output *strings.Builder, result control.HumanRead) {
	fmt.Fprintln(output, "\nHuman-only read")
	if result.PR.Title != nil {
		fmt.Fprintf(output, "  PR title %q\n", *result.PR.Title)
	}
	if result.PR.Draft != nil {
		fmt.Fprintf(output, "  PR draft %t\n", *result.PR.Draft)
	}
	if result.PR.Head != nil {
		fmt.Fprintf(output, "  PR head %q\n", *result.PR.Head)
	}
	if len(result.Checks) > 0 {
		fmt.Fprintln(output, "\nChecks")
	}
	for i, check := range result.Checks {
		fmt.Fprintf(output, "  Check %d", i+1)
		if check.Name != nil {
			fmt.Fprintf(output, " | name %q", *check.Name)
		}
		if check.Status != nil {
			fmt.Fprintf(output, " | status %q", *check.Status)
		}
		fmt.Fprintln(output)
	}
}

func formatReceipt(output *strings.Builder, receipt ledger.Receipt, app *github.AppConfig) {
	fmt.Fprintf(output, "Grant %s for %s PR #%d\n", receipt.RootGrantID, receipt.Resource.Repo, receipt.Resource.PR)
	fmt.Fprintln(output, upstreamDescription(app))
	fmt.Fprintf(output, "Plan version %d | SHA-256 digest %s\n", receipt.Version, receipt.Digest)
	if receipt.Baseline.Version != 0 {
		fmt.Fprintf(output, "Reviewed against approved plan version %d\n", receipt.Baseline.Version)
	}
	if validHex(receipt.Pin, 40) {
		fmt.Fprintf(output, "Pinned head %s\n", receipt.Pin)
	}
	fmt.Fprintf(output, "Approved by %s at %s\n", receipt.Approver, formatTime(receipt.ApprovedAt))
	fmt.Fprintf(output, "Status %s | effective end %s | deadline %s\n", receipt.EndReason, formatTime(receipt.EndTime), formatTime(receipt.ExpiresAt))
	fmt.Fprintf(output, "Shared usage %d of %d upstream requests\n", receipt.Used, receipt.Cap)
	fmt.Fprintln(output, "\nCalls")
	if len(receipt.Calls) == 0 {
		fmt.Fprintln(output, "  No calls recorded")
	}
	for _, call := range receipt.Calls {
		fmt.Fprintf(output, "  Actor %q | grant %q | action %q | decision %q", call.ActorID, call.GrantID, call.Action, call.Decision)
		if call.Reason != "" {
			fmt.Fprintf(output, " (%q)", call.Reason)
		}
		if call.Suppressed {
			fmt.Fprint(output, " | result suppressed")
		}
		if call.Replay {
			fmt.Fprint(output, " | replay")
		}
		attemptCount := len(call.Attempts)
		attemptLabel := "attempts"
		if attemptCount == 1 {
			attemptLabel = "attempt"
		}
		fmt.Fprintf(output, " | %d %s | shared usage %d\n", attemptCount, attemptLabel, call.Used)
		for _, attempt := range call.Attempts {
			fmt.Fprintf(output, "    Page %d | outcome %q", attempt.Page, attempt.Outcome)
			if attempt.Reason != "" {
				fmt.Fprintf(output, " (%q)", attempt.Reason)
			}
			fmt.Fprintf(output, " | reserved %s", formatTime(attempt.ReservedAt))
			if !attempt.FinishedAt.IsZero() {
				fmt.Fprintf(output, " | finished %s", formatTime(attempt.FinishedAt))
			}
			fmt.Fprintln(output)
		}
	}
}

func formatTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339Nano)
}

func scopeText(values []string) string {
	if len(values) == 0 {
		return "none"
	}
	return strings.Join(values, ", ")
}
