package permissiondraft

import (
	"encoding/json"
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
