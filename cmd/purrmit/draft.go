package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/optimm/Purrmit/internal/permissiondraft"
)

const agentDraftUsage = `Usage: purrmit agent draft [--interpret] [--json]
       purrmit agent draft --interpret --json --evidence
Read one permission request from stdin until EOF.`

func runAgentDraft(ctx context.Context, args []string, input io.Reader, out io.Writer,
	review func(context.Context, string) (permissiondraft.Result, error),
	interpret func(context.Context, string) (permissiondraft.Suggestion, error),
) error {
	if len(args) == 1 && (args[0] == "help" || args[0] == "-h" || args[0] == "--help") {
		_, err := fmt.Fprintln(out, agentDraftUsage)
		return err
	}
	flags := make(map[string]bool, 3)
	for _, arg := range args {
		if (arg != "--json" && arg != "--interpret" && arg != "--evidence") || flags[arg] {
			return errors.New(agentDraftUsage)
		}
		flags[arg] = true
	}
	asJSON := flags["--json"]
	includeEvidence := flags["--evidence"]
	if includeEvidence && !(asJSON && flags["--interpret"]) {
		return errors.New(agentDraftUsage)
	}

	text, err := readAgentDraft(ctx, input)
	if err != nil {
		return err
	}
	if flags["--interpret"] {
		suggestion, err := interpret(ctx, text)
		if err != nil {
			return err
		}
		return writeAgentSuggestion(out, suggestion, asJSON, includeEvidence)
	}
	result, err := review(ctx, text)
	if err != nil {
		return err
	}
	return writeAgentDraft(out, result, asJSON)
}

func writeAgentSuggestion(out io.Writer, suggestion permissiondraft.Suggestion, asJSON, includeEvidence bool) error {
	if includeEvidence {
		return json.NewEncoder(out).Encode(struct {
			permissiondraft.Suggestion
			EvidenceSpans map[string][]permissiondraft.EvidenceSpan `json:"evidence_spans"`
		}{suggestion, suggestion.EvidenceSpans()})
	}
	if asJSON {
		return json.NewEncoder(out).Encode(suggestion)
	}
	fields := suggestion.Fields
	_, err := fmt.Fprintf(out, "Permission suggestions for confirmation\n\nAgent: %s\nAction: %s\nMaximum attempts: %s\nDuration (minutes): %s\n\nConfirm every value and enter any missing values when setting up the profile.\n",
		formatSuggestion(fields.Agent), formatSuggestion(fields.Action), formatSuggestion(fields.Attempts), formatSuggestion(fields.Minutes))
	return err
}

func formatSuggestion[T string | int](value *T) string {
	if value == nil {
		return "needs input"
	}
	return fmt.Sprint(*value)
}

func readAgentDraft(ctx context.Context, input io.Reader) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	type readResult struct {
		data []byte
		err  error
	}
	read := make(chan readResult, 1)
	// Some stdin descriptors do not support read deadlines. Let a canceled
	// command return without waiting for its input writer to close the stream.
	go func() {
		// Leave room for a final CRLF and a byte that proves the request is
		// oversized, so no truncated prefix can pass the production gate.
		data, err := io.ReadAll(io.LimitReader(input, permissiondraft.InputLimit+3))
		read <- readResult{data, err}
	}()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case result := <-read:
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if result.err != nil {
			return "", errors.New("could not read permission request from stdin")
		}
		if bytes.HasSuffix(result.data, []byte("\n")) {
			result.data = bytes.TrimSuffix(result.data, []byte("\n"))
			result.data = bytes.TrimSuffix(result.data, []byte("\r"))
		}
		return string(result.data), nil
	}
}

func writeAgentDraft(out io.Writer, result permissiondraft.Result, asJSON bool) error {
	if asJSON {
		return json.NewEncoder(out).Encode(result)
	}
	if result.Draft != nil {
		draft := result.Draft
		_, err := fmt.Fprintf(out, "Permission draft for review\n\nAgent: %s\nIntegration: %s\nMaximum attempts: %d\nDuration: %d minutes\n\nChoose a saved credential when you set up the profile.\n",
			draft.Agent, draft.Integration, draft.Cap, draft.Minutes)
		return err
	}
	for _, question := range result.Questions {
		if _, err := fmt.Fprintf(out, "- %s\n", question.Text); err != nil {
			return err
		}
	}
	return nil
}
