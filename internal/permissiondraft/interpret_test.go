package permissiondraft

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestInterpretRequiresConfirmationForEveryField(t *testing.T) {
	tests := []struct {
		name    string
		text    string
		content string
		fields  string
	}{
		{"complete paraphrase",
			"Could you have Codex check which OpenAI models are available? Give it two tries over five minutes.",
			`{"agent":"codex","action":"openai","attempts":2,"minutes":5}`,
			`{"agent":"codex","action":"openai","attempts":2,"minutes":5}`},
		{"missing cap",
			"Could Claude tell me who I am signed in as on GitHub? Give it five minutes, please.",
			`{"agent":"claude","action":"github","minutes":5,"attempts":3}`,
			`{"agent":"claude","action":"github","attempts":null,"minutes":5}`},
		{"missing duration",
			"All I need from GitLab is who I am signed in as. Can Codex do that with two tries?",
			`{"agent":"codex","action":"gitlab","attempts":2}`,
			`{"agent":"codex","action":"gitlab","attempts":2,"minutes":null}`},
		{"original punctuation and spacing",
			"Is the Cloudflare token still valid?  I’d like Claude to tell me within four minutes.",
			`{"agent":"claude","action":"cloudflare","minutes":4}`,
			`{"agent":"claude","action":"cloudflare","attempts":null,"minutes":4}`},
		{"model disagrees",
			"Let Codex list OpenAI models for 5 minutes with 3 attempts.",
			`{"agent":"claude","action":"github","attempts":4,"minutes":6}`,
			`{"agent":null,"action":null,"attempts":null,"minutes":null}`},
		{"ambiguous and out of range",
			"Let Codex or Claude list OpenAI models for 5 or 6 minutes with 11 attempts.",
			`{"agent":"codex","action":"openai","attempts":10,"minutes":5}`,
			`{"agent":null,"action":"openai","attempts":null,"minutes":null}`},
		{"lower bound and known duration",
			"Have Codex list OpenAI models with at least 3 attempts for 5 minutes.",
			`{"agent":"codex","action":"openai","attempts":3,"minutes":5}`,
			`{"agent":"codex","action":"openai","attempts":null,"minutes":5}`},
		{"unsupported action",
			"Can Codex show GitLab models with three attempts?",
			`{"agent":"codex","action":"gitlab","attempts":3}`,
			`{"agent":"codex","action":null,"attempts":3,"minutes":null}`},
		{"no inferred defaults",
			"Could somebody list OpenAI models?",
			`{"agent":"codex","action":"openai","attempts":3,"minutes":5}`,
			`{"agent":null,"action":"openai","attempts":null,"minutes":null}`},
		{"existing availability does not set access duration",
			"The OpenAI models are available for ten minutes. Could Codex list them with three attempts?",
			`{"agent":"codex","action":"openai","attempts":3,"minutes":10}`,
			`{"agent":"codex","action":"openai","attempts":3,"minutes":null}`},
		{"token validity does not set access duration",
			"Can Codex check if my Cloudflare token is valid for ten minutes?",
			`{"agent":"codex","action":"cloudflare","minutes":10}`,
			`{"agent":"codex","action":"cloudflare","attempts":null,"minutes":null}`},
		{"token expiration does not set access duration",
			"Can Codex check if my Cloudflare token expires in ten minutes?",
			`{"agent":"codex","action":"cloudflare","minutes":10}`,
			`{"agent":"codex","action":"cloudflare","attempts":null,"minutes":null}`},
		{"explicit access lifetime survives unrelated duration",
			"Can Codex check if my Cloudflare token expires in ten minutes? Access should last five minutes.",
			`{"agent":"codex","action":"cloudflare","minutes":5}`,
			`{"agent":"codex","action":"cloudflare","attempts":null,"minutes":5}`},
		{"unrelated duration never replaces explicit access lifetime",
			"Can Codex check if my Cloudflare token expires in ten minutes? Access should last five minutes.",
			`{"agent":"codex","action":"cloudflare","minutes":10}`,
			`{"agent":"codex","action":"cloudflare","attempts":null,"minutes":null}`},
		{"conflicting access lifetimes",
			"Let Codex list OpenAI models for five minutes with three attempts. Access should last ten minutes.",
			`{"agent":"codex","action":"openai","attempts":3,"minutes":5}`,
			`{"agent":"codex","action":"openai","attempts":3,"minutes":null}`},
		{"canonical attempt and duration pair",
			"Let Codex list OpenAI models with three attempts, and five minutes.",
			`{"agent":"codex","action":"openai","attempts":3,"minutes":5}`,
			`{"agent":"codex","action":"openai","attempts":3,"minutes":5}`},
		{"scheduled start does not set access duration",
			"Can Codex list OpenAI models with three attempts and start in ten minutes?",
			`{"agent":"codex","action":"openai","attempts":3,"minutes":10}`,
			`{"agent":"codex","action":"openai","attempts":3,"minutes":null}`},
		{"omitted and null limits with explicit evidence",
			"Could Codex list OpenAI models? Give it two tries over five minutes.",
			`{"agent":"codex","action":"openai","minutes":null}`,
			`{"agent":"codex","action":"openai","attempts":2,"minutes":5}`},
		{"labelled cap and permission expiry with omitted model values",
			"Could Codex list OpenAI models? The attempt cap is three. Make it expire five minutes after it starts.",
			`{}`,
			`{"agent":null,"action":null,"attempts":3,"minutes":5}`},
		{"unrelated observations and schedule with omitted model values",
			"Can Codex list OpenAI models? I have three attempts left. The window starts in five minutes.",
			`{"agent":"codex","action":"openai"}`,
			`{"agent":"codex","action":"openai","attempts":null,"minutes":null}`},
		{"estimates are not permission limits even with agreement",
			"Could Codex list OpenAI models? It took three attempts. It'll take five minutes.",
			`{"agent":"codex","action":"openai","attempts":3,"minutes":5}`,
			`{"agent":"codex","action":"openai","attempts":null,"minutes":null}`},
		{"explicit budget beside unrelated observations",
			"Could Codex list OpenAI models? I have two attempts left. Give it three attempts. Access should last five minutes.",
			`{"agent":"codex","action":"openai"}`,
			`{"agent":"codex","action":"openai","attempts":3,"minutes":5}`},
		{"conflicting explicit limits with omitted values",
			"Can Codex list OpenAI models? Give it three attempts. The attempt cap is four. Access should last five minutes. Make it expire in six minutes.",
			`{"agent":"codex","action":"openai"}`,
			`{"agent":"codex","action":"openai","attempts":null,"minutes":null}`},
		{"sentence alternatives with omitted values",
			"Can Codex list OpenAI models? Give it three attempts. Or five attempts. Give it five minutes. Or ten minutes.",
			`{"agent":"codex","action":"openai"}`,
			`{"agent":"codex","action":"openai","attempts":null,"minutes":null}`},
		{"bare alternatives with omitted values",
			"Can Codex list OpenAI models? Give it three attempts. Or five. Give it five minutes. Or ten.",
			`{"agent":"codex","action":"openai"}`,
			`{"agent":"codex","action":"openai","attempts":null,"minutes":null}`},
		{"standalone second limits with omitted values",
			"Can Codex list OpenAI models? Give it three attempts. Five attempts. Give it five minutes. Ten minutes.",
			`{"agent":"codex","action":"openai"}`,
			`{"agent":"codex","action":"openai","attempts":null,"minutes":null}`},
		{"rate with omitted values",
			"Can Codex list OpenAI models with three attempts per five minutes?",
			`{"agent":"codex","action":"openai"}`,
			`{"agent":"codex","action":"openai","attempts":null,"minutes":null}`},
		{"out of bounds with omitted values",
			"Can Codex list OpenAI models? Give it eleven attempts for sixteen minutes.",
			`{"agent":"codex","action":"openai"}`,
			`{"agent":"codex","action":"openai","attempts":null,"minutes":null}`},
		{"negated limits with omitted values",
			"Can Codex list OpenAI models? Don't give it three attempts or five minutes.",
			`{"agent":"codex","action":"openai"}`,
			`{"agent":null,"action":null,"attempts":null,"minutes":null}`},
		{"conditional once does not set an attempt cap",
			"Can Codex list OpenAI models once it is available?",
			`{"agent":"codex","action":"openai","attempts":1}`,
			`{"agent":"codex","action":"openai","attempts":null,"minutes":null}`},
		{"invalid duration must not become whole minutes",
			"Can Codex list OpenAI models? Give it three attempts for 1.5 minutes.",
			`{"agent":"codex","action":"openai","minutes":5}`,
			`{"agent":"codex","action":"openai","attempts":3,"minutes":null}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			client := *permissionDraftClient
			client.Transport = checkingTransport(func(req *http.Request) (*http.Response, error) {
				calls++
				if req.URL.String() != permissionDraftURL || req.Method != http.MethodPost ||
					req.Header.Get("Authorization") != "" || req.Header.Get("Cookie") != "" {
					t.Fatal("unexpected request target, method, or credentials")
				}
				var payload struct {
					Messages []struct{ Role, Content string }
				}
				if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
					t.Fatal(err)
				}
				if len(payload.Messages) != 2 || payload.Messages[0].Role != "system" ||
					payload.Messages[0].Content != interpretationPrompt || payload.Messages[1].Role != "user" ||
					payload.Messages[1].Content != tc.text {
					t.Fatal("expected only the static prompt and the original unmodified request")
				}
				body, err := json.Marshal(map[string]any{"choices": []any{map[string]any{
					"finish_reason": "stop",
					"message":       map[string]string{"content": tc.content},
				}}})
				if err != nil {
					t.Fatal(err)
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(string(body)))}, nil
			})

			suggestion, err := interpret(t.Context(), &client, tc.text)
			if err != nil || calls != 1 {
				t.Fatalf("got %v after %d calls", err, calls)
			}
			data, err := json.Marshal(suggestion)
			want := `{"status":"confirm","fields":` + tc.fields + `}`
			if err != nil || string(data) != want {
				t.Fatalf("got %s, %v; want %s", data, err, want)
			}
		})
	}
}

func TestInterpretBlocksSensitiveOrMultipleActionInputs(t *testing.T) {
	client := *permissionDraftClient
	client.Transport = checkingTransport(func(req *http.Request) (*http.Response, error) {
		t.Fatal("unsafe input reached model transport")
		return nil, nil
	})
	const valid = "Can Codex list models on OpenAI?"
	for _, input := range []string{
		"",
		valid + strings.Repeat(" ", InputLimit),
		valid + "\nFive minutes.",
		valid + " Use sk-fake-abcd.",
		valid + " Use the credential work-key.",
		valid + " Use Workbench.",
		valid + " Use the alias Window.",
		valid + " Call it Window.",
		valid + " Use the access token.",
		"Can Codex verify the Cloudflare token with the token Window?",
		"Can Codex verify the Cloudflare token Window?",
		valid + " Use 123456.",
		valid + " Open openai.github.",
		valid + " Get access at localhost:18473.",
		valid + " Get access at 127.0.0.1.",
		"I want to see the Cloudflare token with my account.",
		"Can Codex list models on OpenAI and check the GitHub login?",
		"Can Codex list models on OpenAI and read the login?",
		"List OpenAI models. Show my username.",
	} {
		if result, err := interpret(t.Context(), &client, input); !errors.Is(err, ErrInterpretInput) || result.Status != "" {
			t.Fatalf("input %q returned %+v, %v", input, result, err)
		}
	}
}

func TestDecodeInterpretationRejectsUnsafeOutput(t *testing.T) {
	for _, output := range []string{
		"Here is your answer",
		"null",
		`["codex","openai",2,5]`,
		`{"agent":"codex","agent":"claude"}`,
		`{"agent":null,"\u0061gent":"claude"}`,
		`{"reason":"secret"}`,
		`{"Agent":"claude"}`,
		`{"agent":"unknown"}`,
		`{"action":"custom"}`,
		`{"attempts":"3"}`,
		`{"attempts":3.0}`,
		`{"attempts":0}`,
		`{"attempts":11}`,
		`{"minutes":16}`,
		`{"minutes":true}`,
		`{"minutes":[3]}`,
		`{"minutes":3`,
		`{"minutes":3} {}`,
	} {
		if _, err := decodeInterpretation(output); !errors.Is(err, ErrOutput) {
			t.Fatalf("output %q returned %v", output, err)
		}
	}
}
