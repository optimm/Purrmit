package main

import (
	"bytes"
	"os"
	"testing"
)

func TestRun(t *testing.T) {
	tests := []struct {
		name  string
		args  []string
		usage bool
		want  string
		fails bool
	}{
		{name: "no command", usage: true},
		{name: "help", args: []string{"help"}, usage: true},
		{name: "short help flag", args: []string{"-h"}, usage: true},
		{name: "long help flag", args: []string{"--help"}, usage: true},
		{name: "version command", args: []string{"version"}, want: "Purrmit v0.1.0-alpha.1\n"},
		{name: "version flag", args: []string{"--version"}, want: "Purrmit v0.1.0-alpha.1\n"},
		{name: "demo", args: []string{"demo"}},
		{name: "unknown command", args: []string{"invalid"}, fails: true},
		{name: "unexpected option", args: []string{"demo", "--extra"}, fails: true},
		{name: "missing database path", args: []string{"demo", "--db"}, fails: true},
		{name: "empty database path", args: []string{"demo", "--db", ""}, fails: true},
		{name: "option in place of database path", args: []string{"demo", "--db", "--help"}, fails: true},
		{name: "extra database argument", args: []string{"demo", "--db", "ledger.db", "extra"}, fails: true},
		{name: "help with extra argument", args: []string{"help", "demo"}, fails: true},
		{name: "version with extra argument", args: []string{"--version", "demo"}, fails: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			err := run(tt.args, &out)
			if (err != nil) != tt.fails {
				t.Fatalf("run(%q) error = %v, want error: %v", tt.args, err, tt.fails)
			}
			if tt.usage && out.String() != usage {
				t.Errorf("run(%q) output = %q, want %q", tt.args, out.String(), usage)
			}
			if tt.want != "" && out.String() != tt.want {
				t.Errorf("run(%q) output = %q, want %q", tt.args, out.String(), tt.want)
			}
			if tt.fails && out.Len() != 0 {
				t.Errorf("run(%q) wrote output before rejecting its arguments", tt.args)
			}
		})
	}
}

func TestHelpUsesPurrmitCommands(t *testing.T) {
	var out bytes.Buffer
	if err := run([]string{"--help"}, &out); err != nil {
		t.Fatal(err)
	}
	assertContains(t, out.String(), "Usage: purrmit --version", "purrmit demo", "purrmit [--state DIR] plan preview", "purrmit vault list", "purrmit agent profile NAME")
	if bytes.Contains(out.Bytes(), []byte("Usage: agent-security ")) ||
		bytes.Contains(out.Bytes(), []byte("\n       agent-security ")) {
		t.Fatal("help advertised a command with the old executable name")
	}
}

func TestPlainDemoCreatesNoFiles(t *testing.T) {
	t.Chdir(t.TempDir())
	var out bytes.Buffer
	if err := run([]string{"demo"}, &out); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(out.Bytes(), []byte("Shared usage 3 of 6 upstream requests")) {
		t.Fatal("plain demo did not print its receipt")
	}
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("plain demo created files: %v", entries)
	}
}
