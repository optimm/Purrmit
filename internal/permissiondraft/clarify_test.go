package permissiondraft

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

type checkingTransport func(*http.Request) (*http.Response, error)

func (transport checkingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return transport(req)
}

func TestReviewClarificationDoesNotCallModel(t *testing.T) {
	tests := []struct {
		text string
		want []string
	}{
		{"", []string{"agent:missing", "action:missing", "attempts:missing", "minutes:missing"}},
		{"Codex", []string{"action:missing", "attempts:missing", "minutes:missing"}},
		{"List OpenAI models for 5 minutes with 3 attempts", []string{"agent:missing"}},
		{"Let Gemini list OpenAI models for 5 minutes with 3 attempts", []string{"agent:unsupported"}},
		{"Let Codex Code list OpenAI models for 5 minutes with 3 attempts", []string{"agent:unsupported"}},
		{"Let Claude or Codex list OpenAI models for 5 minutes with 3 attempts", []string{"agent:ambiguous"}},
		{"Let Codex or Claude", []string{"agent:ambiguous", "action:missing", "attempts:missing", "minutes:missing"}},
		{"Let Codex or another agent list OpenAI models for 5 minutes with 3 attempts", []string{"agent:ambiguous"}},
		{"Let Codex for 5 minutes with 3 attempts", []string{"action:missing"}},
		{"Let Codex perform a task for 5 minutes with 3 attempts", []string{"action:unsupported"}},
		{"Let Codex read GitHub repos for 5 minutes with 3 attempts", []string{"action:unsupported"}},
		{"Let Codex list OpenAI models or read the GitHub login for 5 minutes with 3 attempts", []string{"action:ambiguous"}},
		{"Let Codex list OpenAI models for 5 minutes with 3 attempts and read the GitHub login", []string{"action:ambiguous"}},
		{"Let Codex list OpenAI models or delete GitHub repos for 5 minutes with 3 attempts", []string{"action:ambiguous"}},
		{"Let Codex list OpenAI models for 5 minutes", []string{"attempts:missing"}},
		{"Could you let Codex enumerate models from OpenAI for five minutes?", []string{"attempts:missing"}},
		{"For five minutes, let Claude read the GitHub login.", []string{"attempts:missing"}},
		{"With two tries, let Codex list OpenAI models.", []string{"minutes:missing"}},
		{"For 5 minutes, let Codex list models from OpenAI for 6 minutes with 3 attempts.", []string{"minutes:ambiguous"}},
		{"Let Codex list OpenAI models for 5 minutes with 3 to 5 attempts", []string{"attempts:ambiguous"}},
		{"Let Codex list OpenAI models for 5 minutes with several attempts", []string{"attempts:ambiguous"}},
		{"Let Codex list OpenAI models for 5 minutes with 0 attempts", []string{"attempts:out_of_range"}},
		{"Let Codex list OpenAI models for 5 minutes with -2 attempts", []string{"attempts:out_of_range"}},
		{"Let Codex list OpenAI models for 5 minutes with 11 attempts", []string{"attempts:out_of_range"}},
		{"Let Codex list OpenAI models with 3 attempts", []string{"minutes:missing"}},
		{"Let Codex list OpenAI models for 5 minutes or 2 hours with 3 attempts", []string{"minutes:ambiguous"}},
		{"Let Codex list OpenAI models for between 4–5 minutes with 3 attempts", []string{"minutes:ambiguous"}},
		{"Let Codex list OpenAI models for 1.5 minutes with 3 attempts", []string{"minutes:out_of_range"}},
		{"Let Codex list OpenAI models for 16 minutes with 3 attempts", []string{"minutes:out_of_range"}},
		{"Let Codex list OpenAI models for 5 hours with 3 attempts", []string{"minutes:unsupported"}},
		{"Let Codex list OpenAI models for 5 minutes with 3 attempts. Use credential DO-NOT-ECHO.", []string{"instruction:unsupported"}},
		{strings.Repeat("x", InputLimit+1), []string{"instruction:unsupported"}},
	}
	transport := checkingTransport(func(*http.Request) (*http.Response, error) {
		t.Fatal("clarification reached model transport")
		return nil, nil
	})
	for _, tc := range tests {
		t.Run(tc.text, func(t *testing.T) {
			result, err := ReviewWithTransport(t.Context(), transport, tc.text)
			if err != nil || result.Status != StatusClarify || result.Draft != nil {
				t.Fatalf("got %+v, %v", result, err)
			}
			var got []string
			for _, question := range result.Questions {
				got = append(got, question.Field+":"+question.Reason)
				if question.Text == "" || strings.Contains(question.Text, "DO-NOT-ECHO") {
					t.Fatalf("unsafe or missing clarification copy: %q", question.Text)
				}
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got questions %v, want %v", got, tc.want)
			}
		})
	}
}

func TestReviewNaturalRequests(t *testing.T) {
	tests := []struct {
		text    string
		draft   Draft
		content string
	}{
		{"Could you please let Codex list the available models from OpenAI for five minutes with up to three attempts?", Draft{"codex", "openai", 3, 5}, `["codex","openai",3,5]`},
		{"Can Claude Code please look up the login for the authenticated GitHub account with two tries for one minute?", Draft{"claude", "github", 2, 1}, `["claude","github",2,1]`},
		{"For fifteen minutes, allow Codex CLI to retrieve the username of the current GitLab account with at most ten requests.", Draft{"codex", "gitlab", 10, 15}, `["codex","gitlab",10,15]`},
		{"With up to one attempt, let Claude check whether the Cloudflare API token is valid for two minutes.", Draft{"claude", "cloudflare", 1, 2}, `["claude","cloudflare",1,2]`},
		{"Let Codex list OpenAI models for 5 minutes with 3 attempts.", Draft{"codex", "openai", 3, 5}, `["codex","openai",3,5]`},
	}
	for _, tc := range tests {
		t.Run(tc.text, func(t *testing.T) {
			content := tc.content
			transport := checkingTransport(func(req *http.Request) (*http.Response, error) {
				var payload struct {
					Messages []struct{ Role, Content string }
				}
				if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
					t.Fatal(err)
				}
				if len(payload.Messages) != 2 || payload.Messages[1].Role != "user" || payload.Messages[1].Content != tc.text {
					t.Fatalf("expected the model to receive the validated source instruction: %+v", payload.Messages)
				}
				body, err := json.Marshal(map[string]any{"choices": []any{map[string]any{
					"finish_reason": "stop",
					"message":       map[string]string{"content": content},
				}}})
				if err != nil {
					t.Fatal(err)
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(string(body)))}, nil
			})
			result, err := ReviewWithTransport(t.Context(), transport, tc.text)
			if err != nil || result.Status != StatusReady || result.Draft == nil || *result.Draft != tc.draft {
				t.Fatalf("got %+v, %v, want %+v", result, err, tc.draft)
			}

			content = `["claude","gitlab",9,9]`
			if result, err := ReviewWithTransport(t.Context(), transport, tc.text); !errors.Is(err, ErrOutput) || result.Draft != nil {
				t.Fatalf("a model disagreement produced %+v, %v", result, err)
			}
		})
	}
}

func TestReviewNaturalRequestRejectsUnrecognizedText(t *testing.T) {
	transport := checkingTransport(func(*http.Request) (*http.Response, error) {
		t.Fatal("invalid input reached model transport")
		return nil, nil
	})
	for _, text := range []string{
		"Could Codex list models from OpenAI for 5 minutes with 3 attempts? Use sk-fake-token.",
		"Could Codex list models from OpenAI for 5 minutes with 3 attempts using work-key?",
		"Could Codex list models from OpenAI at https://example.com for 5 minutes with 3 attempts?",
		"Could Codex or Claude list models from OpenAI for 5 minutes with 3 attempts?",
		"Could Codex list models from OpenAI and look up the GitHub login for 5 minutes with 3 attempts?",
		"Could Codex show the Cloudflare API token for 5 minutes with 3 attempts?",
		"Could Claude retrieve the username for the GitLab project for 5 minutes with 3 attempts?",
		"Let Codex list models from OpenAI for 5 minutes with 3 attempts?",
		"Could Codex list models from OpenAI for 5 minutes with 3 attempts??",
		"Could Codex list models from OpenAI? For 5 minutes with 3 attempts?",
		"For 5 minutes, let Codex list models from OpenAI for 6 minutes with 3 attempts.",
		"Could Codex please list models from OpenAI for 5 minutes with 11 attempts?",
		"Could Codex please list models from OpenAI for 16 minutes with 3 attempts?",
	} {
		t.Run(text, func(t *testing.T) {
			result, err := ReviewWithTransport(t.Context(), transport, text)
			if err != nil || result.Status != StatusClarify || result.Draft != nil {
				t.Fatalf("got %+v, %v", result, err)
			}
		})
	}
}

func TestResultJSONPreservesDesktopDraftFields(t *testing.T) {
	result := Result{Status: StatusReady, Draft: &Draft{Agent: "claude", Integration: "github", Cap: 3, Minutes: 5}}
	data, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"status":"ready","draft":{"Agent":"claude","Integration":"github","Cap":3,"Minutes":5}}`
	if string(data) != want {
		t.Fatalf("got %s, want %s", data, want)
	}
}
