package worker

import (
	"bytes"
	"strings"
	"testing"
)

func TestWorkerProtocol(t *testing.T) {
	const action = "CALL github.pr.read\n"
	for _, tt := range []struct {
		name, input, output string
		wantError           bool
	}{
		{name: "accepted", input: "START\nOK\n", output: "READY\n" + action},
		{name: "missing start", input: "", output: "READY\n", wantError: true},
		{name: "unexpected command", input: "HELLO\nOK\n", output: "READY\n", wantError: true},
		{name: "wrong line ending", input: "START\r\nOK\n", output: "READY\n", wantError: true},
		{name: "missing OK", input: "START\n", output: "READY\n" + action, wantError: true},
		{name: "unexpected response", input: "START\nERROR\n", output: "READY\n" + action, wantError: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			err := runProtocol(action, strings.NewReader(tt.input), &out)
			if (err != nil) != tt.wantError || out.String() != tt.output {
				t.Fatalf("output = %q, error = %v", out.String(), err)
			}
		})
	}
}

func TestWorkerProtocolBoundsInput(t *testing.T) {
	input := strings.NewReader(strings.Repeat("x", 4096))
	var out bytes.Buffer
	if err := runProtocol("DELEGATE\n", input, &out); err == nil || input.Len() != 4096-len("START\n") {
		t.Fatalf("remaining bytes = %d, error = %v", input.Len(), err)
	}
}

func TestWorkerRejectsInvalidRoleWithoutWriting(t *testing.T) {
	var out bytes.Buffer
	if err := Run("admin", strings.NewReader("START\nOK\n"), &out); err == nil || out.Len() != 0 {
		t.Fatalf("output = %q, error = %v", out.String(), err)
	}
}

func TestVerifyEnvironment(t *testing.T) {
	defaults := []string{
		"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
		"HOSTNAME=123456789abc",
		"HOME=/",
	}
	if err := verifyEnvironment(defaults); err != nil {
		t.Fatal(err)
	}
	for _, entry := range []string{
		"GITHUB_TOKEN=secret-marker",
		"DOCKER_HOST=unix:///run/docker.sock",
		"SSH_AUTH_SOCK=/tmp/socket",
		"PATH=/tmp/bin",
		"HOSTNAME=abcd1234ABCZ",
		"HOME=/tmp/user",
	} {
		err := verifyEnvironment([]string{entry})
		if err == nil || strings.Contains(err.Error(), entry) || strings.Contains(err.Error(), "secret-marker") {
			t.Errorf("expected a generic rejection of an unexpected environment entry, got %v", err)
		}
	}
}
