package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"agent-security/internal/demo"
	"agent-security/internal/ledger/sqlite"
)

const usage = "Usage: agent-security demo\n       agent-security demo --db PATH\n"

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string, out io.Writer) error {
	if len(args) == 0 {
		_, err := io.WriteString(out, usage)
		return err
	}
	switch args[0] {
	case "demo":
		return runDemo(args[1:], out)
	case "help", "-h", "--help":
		if len(args) != 1 {
			return fmt.Errorf("unexpected arguments %q", args)
		}
		_, err := io.WriteString(out, usage)
		return err
	default:
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func runDemo(args []string, out io.Writer) error {
	if len(args) == 0 {
		return demo.Run(out)
	}
	if len(args) != 2 || args[0] != "--db" || args[1] == "" || strings.HasPrefix(args[1], "-") {
		return errors.New("expected demo --db PATH")
	}

	store, err := sqlite.Create(args[1])
	if err != nil {
		return fmt.Errorf("create SQLite demo ledger: %w", err)
	}
	runErr := demo.RunWithStore(out, store)
	if err := store.Close(); err != nil {
		return errors.Join(runErr, fmt.Errorf("close SQLite demo ledger: %w", err))
	}
	return runErr
}
