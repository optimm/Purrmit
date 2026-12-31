package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"agent-security/internal/permissiondraft"
)

const agentDraftUsage = "Usage: purrmit agent draft [--json]\nRead one permission request from stdin until EOF."

func runAgentDraft(ctx context.Context, args []string, input io.Reader, out io.Writer, review func(context.Context, string) (permissiondraft.Result, error)) error {
	var asJSON bool
	switch {
	case len(args) == 0:
	case len(args) == 1 && args[0] == "--json":
		asJSON = true
	case len(args) == 1 && (args[0] == "help" || args[0] == "-h" || args[0] == "--help"):
		_, err := fmt.Fprintln(out, agentDraftUsage)
		return err
	default:
		return errors.New(agentDraftUsage)
	}

	text, err := readAgentDraft(ctx, input)
	if err != nil {
		return err
	}
	result, err := review(ctx, text)
	if err != nil {
		return err
	}
	return writeAgentDraft(out, result, asJSON)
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
