package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/optimm/Purrmit/internal/control"
)

func TestDesktopState(t *testing.T) {
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{name: "default", want: filepath.Join(home, ".agent-security")},
		{name: "explicit", args: []string{"--state", home}, want: home},
		{name: "relative", args: []string{"--state", "relative"}, want: filepath.Join(cwd, "relative")},
		{name: "empty", args: []string{"--state="}},
		{name: "extra argument", args: []string{"--state", home, "other"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := desktopState(tc.args)
			if got != tc.want || (err != nil) != (tc.want == "") {
				t.Fatalf("desktopState(%q) = %q, %v", tc.args, got, err)
			}
		})
	}
}

func TestDesktopUnavailableBroker(t *testing.T) {
	app := newApp(filepath.Join(t.TempDir(), "private-state"), false)
	t.Cleanup(app.close)
	if got, err := app.Overview(); got != "" || err != errBrokerUnavailable {
		t.Fatalf("unavailable broker returned %q, %v", got, err)
	}
}

func decodeResponse(t *testing.T, data string, err error) control.Response {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	var resp control.Response
	if err := json.Unmarshal([]byte(data), &resp); err != nil {
		t.Fatal(err)
	}
	return resp
}
