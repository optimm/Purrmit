package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/optimm/Purrmit/internal/vault"
)

type fakeVaultStore struct {
	added   string
	method  string
	url     string
	saved   []byte
	buffer  []byte
	removed string
	names   []string
	err     error
}

func (s *fakeVaultStore) Add(name string, secret []byte) error {
	s.added, s.saved, s.buffer = name, bytes.Clone(secret), secret[:cap(secret)]
	return s.err
}

func (s *fakeVaultStore) AddAPI(name, method, url string, secret []byte) error {
	s.method, s.url = method, url
	return s.Add(name, secret)
}

func (s *fakeVaultStore) List() ([]string, error) { return s.names, s.err }

func (s *fakeVaultStore) Remove(name string) error {
	s.removed = name
	return s.err
}

func vaultInputPipe(t *testing.T, data string) *os.File {
	t.Helper()
	input, producer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { input.Close() })
	go func() {
		defer producer.Close()
		io.WriteString(producer, data)
	}()
	return input
}

func TestVaultAddInput(t *testing.T) {
	max := strings.Repeat("s", vault.MaxBytes)
	tests := []struct {
		name, data, want string
	}{
		{name: "plain", data: "some-secret", want: "some-secret"},
		{name: "maximum with CRLF", data: max + "\r\n", want: max},
		{name: "one final newline", data: "some-secret\n\n", want: "some-secret\n"},
		{name: "bare CR stays", data: "some-secret\r", want: "some-secret\r"},
		{name: "empty"},
		{name: "only CRLF", data: "\r\n"},
		{name: "one over limit", data: max + "s"},
		{name: "too large with CRLF", data: max + "s\r\n"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			input := vaultInputPipe(t, test.data)
			store := &fakeVaultStore{}
			var output bytes.Buffer
			err := runVault([]string{"add", "example-token", "--stdin"}, input, &output, store)
			if (err != nil) != (test.want == "") {
				t.Fatalf("unexpected error result: %v", err)
			}
			if output.Len() != 0 || string(store.saved) != test.want {
				t.Fatal("unexpected store input or output")
			}
			if test.want != "" && store.added != "example-token" {
				t.Fatal("valid entry did not reach the store")
			}
			if !bytes.Equal(store.buffer, make([]byte, len(store.buffer))) {
				t.Fatal("input buffer was not cleared")
			}
		})
	}
}

func TestVaultCommandsAndRedaction(t *testing.T) {
	const canary = "DoNotPrintThisSecret"
	var output bytes.Buffer
	store := &fakeVaultStore{names: []string{"a", "second-token"}}
	if err := runVault([]string{"list"}, nil, &output, store); err != nil || output.String() != "a\nsecond-token\n" {
		t.Fatal("vault list did not print names on separate lines")
	}
	output.Reset()
	if err := runVault([]string{"remove", "a", "--confirm"}, nil, &output, store); err != nil || store.removed != "a" || output.Len() != 0 {
		t.Fatal("vault remove did not complete silently")
	}
	store.removed = ""
	store.err = errors.New(canary)
	for _, args := range [][]string{
		{"add", "a", "--stdin", canary},
		{"add", canary, "--stdin"},
		{"list", canary},
		{"remove", "a"},
		{"remove", "a", canary},
		{"remove", canary, "--confirm"},
		{"--help", canary},
		{canary},
	} {
		err := runVault(args, nil, &output, store)
		if err == nil || strings.Contains(err.Error(), canary) || output.Len() != 0 {
			t.Fatal("malformed vault command was accepted or exposed input")
		}
	}
	if store.removed != "" || store.added != "" {
		t.Fatal("malformed vault command modified the store")
	}
	for _, args := range [][]string{{"add", "a", "--stdin"}, {"list"}, {"remove", "a", "--confirm"}} {
		err := runVault(args, vaultInputPipe(t, canary), &output, store)
		if err == nil || strings.Contains(err.Error(), canary) || output.Len() != 0 {
			t.Fatal("vault failure exposed input")
		}
	}
	if !bytes.Equal(store.buffer, make([]byte, len(store.buffer))) {
		t.Fatal("store error left contents in the input buffer")
	}
	store.err = fmt.Errorf("%s: %w", canary, vault.ErrExists)
	err := runVault([]string{"add", "a", "--stdin"}, vaultInputPipe(t, canary), &output, store)
	if err == nil || err.Error() != "vault name already exists" || output.Len() != 0 {
		t.Fatal("duplicate response did not produce a safe diagnostic")
	}
}

func TestVaultAddAPIRegistration(t *testing.T) {
	const endpoint = "https://api.example.com/v1/status"
	const token = "fixture-token.123_~+/="
	args := []string{"add-api", "api-key", "GET", endpoint, "--stdin"}
	input := vaultInputPipe(t, token+"\r\n")
	store := &fakeVaultStore{}
	var output bytes.Buffer
	if err := runVault(args, input, &output, store); err != nil || store.added != "api-key" ||
		store.method != "GET" || store.url != endpoint || string(store.saved) != token || output.Len() != 0 {
		t.Fatalf("unexpected API vault registration: %v", err)
	}
	if !bytes.Equal(store.buffer, make([]byte, len(store.buffer))) {
		t.Fatal("registration left contents in the input buffer")
	}
	input, err := os.CreateTemp(t.TempDir(), "api-input")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { input.Close() })
	store = &fakeVaultStore{}
	if err := runVault(args, input, &output, store); err == nil || !strings.Contains(err.Error(), "pipe") || store.added != "" {
		t.Fatalf("API vault registration accepted regular file stdin: %v", err)
	}
	for _, malformed := range [][]string{
		{"add-api", "api-key", "POST", endpoint, "--stdin"},
		{"add-api", "api-key", "GET", endpoint + "?token=" + token, "--stdin"},
		{"add-api", "api-key", "GET", endpoint, token},
		{"add-api", "api-key", "GET", endpoint, "--stdin", token},
	} {
		if err := runVault(malformed, nil, &output, store); err == nil || store.added != "" ||
			strings.Contains(err.Error(), token) || strings.Contains(err.Error(), endpoint) || output.Len() != 0 {
			t.Fatal("invalid API registration accepted or disclosed arguments")
		}
	}
	store.err = fmt.Errorf("%s: %w", token, vault.ErrInvalidSecret)
	if err := runVault(args, vaultInputPipe(t, token), &output, store); err == nil || !strings.Contains(err.Error(), "8 to 2048 bytes") ||
		strings.Contains(err.Error(), token) || strings.Contains(err.Error(), endpoint) || output.Len() != 0 {
		t.Fatal("invalid API bearer token error exposed input or omitted guidance")
	}
	if !bytes.Equal(store.buffer, make([]byte, len(store.buffer))) {
		t.Fatal("failed registration left contents in the input buffer")
	}
}

func TestVaultRejectsRegularFileStdin(t *testing.T) {
	input, err := os.CreateTemp(t.TempDir(), "input")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { input.Close() })
	store := &fakeVaultStore{}
	if err := runVault([]string{"add", "a", "--stdin"}, input, io.Discard, store); err == nil || store.added != "" {
		t.Fatal("vault add accepted a regular file as stdin")
	}
}

func TestVaultHelpAndStateFlag(t *testing.T) {
	var output bytes.Buffer
	if err := run([]string{"vault", "--help"}, &output); err != nil || !strings.Contains(output.String(), "purrmit vault add NAME --stdin") ||
		!strings.Contains(output.String(), "purrmit vault add-api NAME METHOD URL --stdin") {
		t.Fatal("vault help was unavailable")
	}
	output.Reset()
	if err := run([]string{"--state", t.TempDir(), "vault", "list"}, &output); err == nil || output.Len() != 0 {
		t.Fatal("vault accepted a state directory")
	}
}
