package main

import (
	"bytes"
	"testing"
)

func TestRun(t *testing.T) {
	tests := []struct {
		name  string
		args  []string
		usage bool
		fails bool
	}{
		{name: "no command", usage: true},
		{name: "help", args: []string{"help"}, usage: true},
		{name: "short help flag", args: []string{"-h"}, usage: true},
		{name: "long help flag", args: []string{"--help"}, usage: true},
		{name: "demo", args: []string{"demo"}},
		{name: "unknown command", args: []string{"invalid"}, fails: true},
		{name: "unexpected option", args: []string{"demo", "--extra"}, fails: true},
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
		})
	}
}
