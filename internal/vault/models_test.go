package vault

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

const testModelToken = "sk-proj-offline-fake-token"

type modelRoundTripFunc func(*http.Request) (*http.Response, error)

func (f modelRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestModelReaderProjectsIDsAndClearsCredential(t *testing.T) {
	token := []byte(testModelToken)
	calls := 0
	reader, err := newModelReader(token, modelRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.URL.String() != modelListURL || req.Method != http.MethodGet || req.Body != nil {
			t.Errorf("unexpected request shape: %s %s", req.Method, req.URL)
		}
		if req.Header.Get("Authorization") != "Bearer "+testModelToken || len(req.Header) != 1 {
			t.Error("unexpected request headers")
		}
		if _, ok := req.Context().Deadline(); !ok {
			t.Error("request has no deadline")
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"X-Unprojected": {testModelToken}},
			Body: io.NopCloser(strings.NewReader(`{
				"object":"list",
				"data":[
					{"id":"gpt-test","owned_by":"` + testModelToken + `","created":123},
					{"id":"ft:gpt-test:org_id:model.1"}
				]
			}`)),
		}, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(reader.Close)
	alias := *reader
	for _, r := range []*ModelReader{reader, &alias} {
		models, err := r.ListModels(context.Background())
		if want := []string{"gpt-test", "ft:gpt-test:org_id:model.1"}; err != nil || !reflect.DeepEqual(models, want) {
			t.Errorf("ListModels = %v, %v, want %v", models, err, want)
		}
	}
	for _, format := range []string{"%v", "%+v", "%#v"} {
		if strings.Contains(fmt.Sprintf(format, reader), testModelToken) {
			t.Errorf("reader exposes token when formatted with %s", format)
		}
	}
	alias.Close()
	reader.Close()
	if !bytes.Equal(token, make([]byte, len(token))) {
		t.Error("Close did not clear the pinned credential")
	}
	for _, r := range []*ModelReader{reader, &alias, {}, nil} {
		if models, err := r.ListModels(context.Background()); models != nil || err != ErrUnavailable {
			t.Errorf("closed reader returned %v, %v", models, err)
		}
	}
	if calls != 2 {
		t.Errorf("got %d upstream calls, want 2", calls)
	}
}

func TestModelReaderRejectsUnsafeCredentials(t *testing.T) {
	for _, bad := range []string{"", "github_prefixed_token", "sk-", "sk-contains space", "sk-embedded\r\n", "sk-Unicode-π",
		"sk-embedded=padding", "sk-bearer,parameter", "sk-=", "sk-" + strings.Repeat("a", MaxBytes)} {
		token := []byte(bad)
		reader, err := newModelReader(token, nil)
		if reader != nil || err != ErrUnavailable {
			t.Errorf("invalid credential accepted: %v", err)
		}
		if !bytes.Equal(token, make([]byte, len(token))) {
			t.Error("rejected credential was not cleared")
		}
	}
}

func TestModelReaderSuppressesUpstreamFailures(t *testing.T) {
	maxLengthID := `{"id":"` + strings.Repeat("a", maxModelIDBytes) + `"}`
	for _, tc := range []struct {
		name   string
		status int
		body   string
		err    error
	}{
		{name: "redirect", status: http.StatusTemporaryRedirect},
		{name: "authentication error", status: http.StatusUnauthorized, body: testModelToken},
		{name: "transport error", err: errors.New(testModelToken)},
		{name: "malformed JSON", status: http.StatusOK, body: `{"data":[`},
		{name: "trailing JSON", status: http.StatusOK, body: `{"data":[]}{}`},
		{name: "missing data", status: http.StatusOK, body: `{}`},
		{name: "null data", status: http.StatusOK, body: `{"data":null}`},
		{name: "missing id", status: http.StatusOK, body: `{"data":[{}]}`},
		{name: "non-string id", status: http.StatusOK, body: `{"data":[{"id":12}]}`},
		{name: "unsafe id", status: http.StatusOK, body: `{"data":[{"id":"gpt/unsafe"}]}`},
		{name: "non-ASCII id", status: http.StatusOK, body: `{"data":[{"id":"gpt-π"}]}`},
		{name: "control in ID", status: http.StatusOK, body: `{"data":[{"id":"gpt\nunsafe"}]}`},
		{name: "reflected token", status: http.StatusOK, body: `{"data":[{"id":"gpt-valid"},{"id":"gpt:` + testModelToken + `"}]}`},
		{name: "escaped reflected token", status: http.StatusOK, body: `{"data":[{"id":"\u0073` + testModelToken[1:] + `"}]}`},
		{name: "long id", status: http.StatusOK, body: `{"data":[{"id":"` + strings.Repeat("a", maxModelIDBytes+1) + `"}]}`},
		{name: "excess IDs", status: http.StatusOK, body: `{"data":[` + strings.Repeat(`{"id":"gpt-valid"},`, maxModelIDs) + `{"id":"gpt-valid"}]}`},
		{name: "excess aggregate ID bytes", status: http.StatusOK, body: `{"data":[` + strings.Repeat(maxLengthID+",", maxModelTotalIDBytes/maxModelIDBytes) + maxLengthID + `]}`},
		{name: "oversize body", status: http.StatusOK, body: `{"data":[]}` + strings.Repeat(" ", maxModelResponseBytes)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			reader, err := newModelReader([]byte(testModelToken), modelRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				calls++
				if tc.err != nil {
					return nil, tc.err
				}
				return &http.Response{
					StatusCode: tc.status,
					Header:     http.Header{"Location": {"https://invalid.example/" + testModelToken}},
					Body:       io.NopCloser(strings.NewReader(tc.body)),
				}, nil
			}))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(reader.Close)
			if models, err := reader.ListModels(context.Background()); models != nil || err != ErrUnavailable {
				t.Error("upstream failure was not suppressed")
			}
			if calls != 1 {
				t.Errorf("got %d upstream calls, want 1", calls)
			}
		})
	}
}

func TestModelReaderSkipsCanceledRequest(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	reader, err := newModelReader([]byte(testModelToken), modelRoundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("canceled request reached transport")
		return nil, ErrUnavailable
	}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(reader.Close)
	if models, err := reader.ListModels(ctx); models != nil || err != ErrUnavailable {
		t.Errorf("canceled request returned %v, %v", models, err)
	}
}

func TestModelReaderAcceptsEmptyList(t *testing.T) {
	reader, err := newModelReader([]byte(testModelToken), modelRoundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{"data":[]}`)),
		}, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(reader.Close)
	if models, err := reader.ListModels(context.Background()); models == nil || len(models) != 0 || err != nil {
		t.Errorf("ListModels = %v, %v, want empty list", models, err)
	}
}
