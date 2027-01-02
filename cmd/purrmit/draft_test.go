package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/optimm/Purrmit/internal/permissiondraft"
)

const completeDraftRequest = "Let Codex list OpenAI models for 5 minutes with 3 attempts."

func TestAgentDraftClarifiesOffline(t *testing.T) {
	var out bytes.Buffer
	input := strings.NewReader("Let Claude read the GitHub login for 5 minutes.\n")
	if err := runAgentDraft(t.Context(), []string{"--json"}, input, &out, permissiondraft.Review, nil); err != nil {
		t.Fatal(err)
	}
	var got permissiondraft.Result
	if err := json.NewDecoder(&out).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if got.Status != permissiondraft.StatusClarify || got.Draft != nil || len(got.Questions) != 1 || got.Questions[0].Field != "attempts" {
		t.Fatalf("got %+v", got)
	}
}

func TestAgentDraftReadsCompleteRequestFromStdin(t *testing.T) {
	for _, ending := range []string{"", "\n", "\r\n"} {
		t.Run(ending, func(t *testing.T) {
			var out bytes.Buffer
			review := func(_ context.Context, text string) (permissiondraft.Result, error) {
				if text != completeDraftRequest {
					t.Fatalf("got request %q", text)
				}
				return permissiondraft.Result{
					Status: permissiondraft.StatusReady,
					Draft:  &permissiondraft.Draft{Agent: "codex", Integration: "openai", Cap: 3, Minutes: 5},
				}, nil
			}
			if err := runAgentDraft(t.Context(), nil, strings.NewReader(completeDraftRequest+ending), &out, review, nil); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out.String(), "Permission draft for review") || !strings.Contains(out.String(), "Maximum attempts: 3") {
				t.Fatalf("got %q", out.String())
			}
		})
	}
}

func TestAgentDraftInterpretRequiresReview(t *testing.T) {
	agent, action, attempts := "codex", "openai", 3
	const request = "I'd like Codex to look up which models OpenAI offers, with a cap of three attempts."
	interpret := func(_ context.Context, text string) (permissiondraft.Suggestion, error) {
		if text != request {
			t.Fatalf("got request %q", text)
		}
		return permissiondraft.Suggestion{
			Status: permissiondraft.StatusConfirm,
			Fields: permissiondraft.SuggestionFields{Agent: &agent, Action: &action, Attempts: &attempts},
		}, nil
	}
	for _, test := range []struct {
		args []string
		want string
	}{
		{[]string{"--interpret", "--json"}, `{"status":"confirm","fields":{"agent":"codex","action":"openai","attempts":3,"minutes":null}}`},
		{[]string{"--json", "--interpret"}, `"status":"confirm"`},
		{[]string{"--interpret"}, "Confirm every value and enter any missing values"},
	} {
		var out bytes.Buffer
		err := runAgentDraft(t.Context(), test.args, strings.NewReader(request+"\n"), &out, nil, interpret)
		if err != nil || !strings.Contains(out.String(), test.want) || strings.Contains(out.String(), request) {
			t.Fatalf("got %q, %v", out.String(), err)
		}
	}
}

func TestAgentDraftEvidenceRequiresInterpretJSON(t *testing.T) {
	for _, args := range [][]string{
		{"--evidence"},
		{"--json", "--evidence"},
		{"--interpret", "--evidence"},
		{"--interpret", "--json", "--evidence", "--evidence"},
	} {
		var out bytes.Buffer
		err := runAgentDraft(t.Context(), args, nil, &out, nil, nil)
		if err == nil || out.Len() != 0 {
			t.Fatalf("args %v returned %q, %v", args, out.String(), err)
		}
	}
}

func TestAgentDraftEvidenceAddsOnlyOptInSpans(t *testing.T) {
	interpret := func(_ context.Context, text string) (permissiondraft.Suggestion, error) {
		if text != completeDraftRequest {
			t.Fatalf("got request %q", text)
		}
		return permissiondraft.Suggestion{Status: permissiondraft.StatusConfirm}, nil
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--interpret", "--json"}, `{"status":"confirm","fields":{"agent":null,"action":null,"attempts":null,"minutes":null}}`},
		{[]string{"--evidence", "--json", "--interpret"}, `{"status":"confirm","fields":{"agent":null,"action":null,"attempts":null,"minutes":null},"evidence_spans":{"action":[],"agent":[],"attempts":[],"minutes":[]}}`},
	} {
		var out bytes.Buffer
		err := runAgentDraft(t.Context(), tc.args, strings.NewReader(completeDraftRequest+"\r\n"), &out, nil, interpret)
		if err != nil || strings.TrimSpace(out.String()) != tc.want {
			t.Fatalf("got %q, %v; want %q", out.String(), err, tc.want)
		}
	}
}

func TestAgentDraftRejectsOversizeAndMultilineInput(t *testing.T) {
	validPrefix := completeDraftRequest + strings.Repeat(" ", permissiondraft.InputLimit-len(completeDraftRequest))
	for _, text := range []string{
		validPrefix + "\r\nEXCLUDE_FROM_OUTPUT",
		completeDraftRequest + "\nEXCLUDE_FROM_OUTPUT\n",
	} {
		var out bytes.Buffer
		err := runAgentDraft(t.Context(), []string{"--json"}, strings.NewReader(text), &out, permissiondraft.Review, nil)
		if err != nil || !strings.Contains(out.String(), `"status":"clarify"`) || strings.Contains(out.String(), "EXCLUDE_FROM_OUTPUT") {
			t.Fatalf("got %q, %v", out.String(), err)
		}
	}
}

func TestAgentDraftRejectsRequestArgumentsWithoutEchoing(t *testing.T) {
	var out bytes.Buffer
	err := runAgentDraft(t.Context(), []string{"--json", "EXCLUDE_FROM_OUTPUT"}, nil, &out, nil, nil)
	if err == nil || strings.Contains(err.Error(), "EXCLUDE_FROM_OUTPUT") || out.Len() != 0 {
		t.Fatalf("got %q, %v", out.String(), err)
	}
}

func TestReadAgentDraftReturnsOnCancellationWithOpenStdin(t *testing.T) {
	reader, writer := io.Pipe()
	defer reader.Close()
	defer writer.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	errs := make(chan error, 1)
	go func() {
		_, err := readAgentDraft(ctx, reader)
		errs <- err
	}()
	if _, err := io.WriteString(writer, "Let Codex"); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case err := <-errs:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v, want context canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("read blocked after context cancellation")
	}
}
