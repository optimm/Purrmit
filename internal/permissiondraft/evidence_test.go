package permissiondraft

import (
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func TestInterpretEvidenceUsesOriginalRequest(t *testing.T) {
	for _, tc := range []struct {
		name, request, model string
		want                 map[string][]string
	}{
		{
			"spacing and Unicode punctuation",
			"  I’d like  Claude   Code to read the GitLab username for a five–minute window.",
			`{"agent":"claude","action":"gitlab"}`,
			map[string][]string{
				"agent": {"Claude   Code"}, "action": {"read the GitLab username"}, "minutes": {"five–minute"},
			},
		},
		{
			"normalized upper bounds and labeled cap",
			"Can Codex CLI list OpenAI model IDs? The attempt cap is three. Access should last no more than  five minutes.",
			`{"agent":"codex","action":"openai"}`,
			map[string][]string{
				"agent": {"Codex CLI"}, "action": {"list OpenAI model IDs"},
				"attempts": {"The attempt cap is three"}, "minutes": {"five minutes"},
			},
		},
		{
			"explicit action reference",
			"The OpenAI models are available for ten minutes. Could Codex list them with three attempts?",
			`{"agent":"codex","action":"openai","attempts":3,"minutes":10}`,
			map[string][]string{
				"agent": {"Codex"}, "action": {"OpenAI models", "list them"}, "attempts": {"three attempts"},
			},
		},
		{
			"only independent cap conflicts",
			"Can Codex list OpenAI models? Give it three attempts, cap it at four. Access should last five minutes.",
			`{"agent":"codex","action":"openai","attempts":3,"minutes":5}`,
			map[string][]string{
				"agent": {"Codex"}, "action": {"list OpenAI models"}, "minutes": {"five minutes"},
			},
		},
		{
			"coordinate cap labels conflict",
			"Can Codex list OpenAI models? Cap it at three or cap it at four. Access should last five minutes.",
			`{"agent":"codex","action":"openai","attempts":3,"minutes":5}`,
			map[string][]string{
				"agent": {"Codex"}, "action": {"list OpenAI models"}, "minutes": {"five minutes"},
			},
		},
		{
			"withdrawn cap",
			"Can Codex list OpenAI models? Give it five attempts. Actually no limit. Access should last six minutes.",
			`{"agent":"codex","action":"openai","attempts":5,"minutes":6}`,
			map[string][]string{
				"agent": {"Codex"}, "action": {"list OpenAI models"}, "minutes": {"six minutes"},
			},
		},
		{
			"withdrawn duration",
			"Can Codex list OpenAI models? Give it three attempts. Access should last six minutes. Actually no time limit.",
			`{"agent":"codex","action":"openai","attempts":3,"minutes":6}`,
			map[string][]string{
				"agent": {"Codex"}, "action": {"list OpenAI models"}, "attempts": {"three attempts"},
			},
		},
		{
			"unrelated action and agent fragments",
			"Codex is available. Can somebody check OpenAI? The models are available too.",
			`{"agent":"codex","action":"openai"}`,
			map[string][]string{},
		},
		{
			"unrelated coordinated fragments",
			"Can Codex check OpenAI and have the models ready?",
			`{"agent":"codex","action":"openai"}`,
			map[string][]string{"agent": {"Codex"}},
		},
		{
			"model disagreement and second agent",
			"Can Codex or Claude list OpenAI models? Give it three attempts. Access should last five minutes.",
			`{"agent":"codex","action":"github","attempts":4,"minutes":5}`,
			map[string][]string{"minutes": {"five minutes"}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := *permissionDraftClient
			client.Transport = checkingTransport(func(req *http.Request) (*http.Response, error) {
				var payload struct {
					Messages []struct{ Role, Content string }
				}
				if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
					t.Fatal(err)
				}
				if len(payload.Messages) != 2 || payload.Messages[1].Content != tc.request {
					t.Fatalf("unexpected model messages: %+v", payload.Messages)
				}

				body := `{"choices":[{"finish_reason":"stop","message":{"content":` +
					string(mustMarshalString(t, tc.model)) + `}}]}`
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
			})
			got, err := interpret(t.Context(), &client, tc.request)
			if err != nil || got.Status != StatusConfirm {
				t.Fatalf("got %+v, %v", got, err)
			}

			runes := []rune(tc.request)
			fieldSet := map[string]bool{
				"agent": got.Fields.Agent != nil, "action": got.Fields.Action != nil,
				"attempts": got.Fields.Attempts != nil, "minutes": got.Fields.Minutes != nil,
			}
			spans := got.EvidenceSpans()
			if len(spans) != len(fieldSet) {
				t.Fatalf("got evidence fields %+v", spans)
			}
			for field, set := range fieldSet {
				offsets := spans[field]
				if offsets == nil || set != (len(offsets) != 0) {
					t.Fatalf("field %q set=%t with spans %v", field, set, offsets)
				}
				var excerpts []string
				for _, span := range offsets {
					start, end := span[0], span[1]
					if start < 0 || start >= end || end > len(runes) {
						t.Fatalf("field %q has invalid span %v", field, span)
					}
					excerpts = append(excerpts, string(runes[start:end]))
				}
				if !reflect.DeepEqual(excerpts, tc.want[field]) {
					t.Errorf("field %q got excerpts %q, want %q", field, excerpts, tc.want[field])
				}
			}
		})
	}
}

func mustMarshalString(t *testing.T, value string) []byte {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
