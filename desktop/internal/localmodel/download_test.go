package localmodel

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

type testTransport func(*http.Request) (*http.Response, error)

func (f testTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func TestDownloadAllowsHuggingFaceRedirectWithoutReferrer(t *testing.T) {
	urls := []string{
		downloadURL,
		"https://us.aws.cdn.hf.co/file?Signature=synthetic",
		"https://cas-bridge.xethub.hf.co/file?Signature=synthetic",
	}
	calls := 0
	transport := testTransport(func(request *http.Request) (*http.Response, error) {
		if calls >= len(urls) || request.Method != http.MethodGet || request.URL.String() != urls[calls] {
			t.Fatalf("unexpected download request %s %s", request.Method, request.URL)
		}
		for _, name := range []string{"Referer", "Authorization", "Cookie"} {
			if request.Header.Get(name) != "" {
				t.Fatalf("download sent %s header", name)
			}
		}
		calls++
		if calls < len(urls) {
			return &http.Response{
				StatusCode: http.StatusFound,
				Header:     http.Header{"Location": {urls[calls]}},
				Body:       http.NoBody,
			}, nil
		}
		return &http.Response{
			StatusCode:    http.StatusOK,
			ContentLength: 4,
			Body:          io.NopCloser(strings.NewReader("GGUF")),
		}, nil
	})
	body, err := fetchModel(context.Background(), transport, 4)
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	if encoded, err := io.ReadAll(body); err != nil || string(encoded) != "GGUF" || calls != len(urls) {
		t.Fatalf("download = %q, %v, calls = %d", encoded, err, calls)
	}
}

func TestDownloadRejectsUntrustedRedirect(t *testing.T) {
	for _, target := range []string{
		"http://huggingface.co/secret",
		"https://huggingface.co.example.org/secret",
		"https://other.hf.co/secret",
		"https://token@huggingface.co/secret",
		"https://huggingface.co:8080/secret",
	} {
		transport := testTransport(func(request *http.Request) (*http.Response, error) {
			if request.URL.String() != downloadURL {
				t.Fatalf("followed untrusted redirect to %s", request.URL)
			}
			return &http.Response{
				StatusCode: http.StatusFound,
				Header:     http.Header{"Location": {target}},
				Body:       http.NoBody,
			}, nil
		})
		if _, err := fetchModel(context.Background(), transport, 4); !errors.Is(err, errDownload) ||
			strings.Contains(err.Error(), target) {
			t.Fatalf("redirect returned %v", err)
		}
	}
}
