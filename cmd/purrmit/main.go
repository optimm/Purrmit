package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/optimm/Purrmit/internal/agenthost"
	"github.com/optimm/Purrmit/internal/demo"
	"github.com/optimm/Purrmit/internal/ledger/sqlite"
	"github.com/optimm/Purrmit/internal/permissiondraft"
	"github.com/optimm/Purrmit/internal/vault"
	"github.com/optimm/Purrmit/internal/worker"
)

const version = "Purrmit v0.1.0-alpha.1"

const usage = `Usage: purrmit --version
       purrmit demo
       purrmit demo --db PATH
       purrmit [--state DIR] serve --repo OWNER/REPO --pr NUMBER
         [--runtime-image sha256:IMAGE_ID --docker-socket /PATH]
         [--github-app-id ID --github-installation-id ID --github-repository-id ID]
       purrmit [--state DIR] plan preview --repo OWNER/REPO --pr NUMBER --duration DURATION --cap COUNT [--checks] [--human-only]
       purrmit [--state DIR] plan approve VERSION --digest SHA256
       purrmit [--state DIR] plan reject VERSION --digest SHA256
       purrmit [--state DIR] grant run GRANT_ID
       purrmit [--state DIR] grant read GRANT_ID
       purrmit [--state DIR] grant revoke GRANT_ID
       purrmit [--state DIR] receipt show GRANT_ID
` + vaultUsage + `
       purrmit agent models NAME --cap N --duration D
       purrmit agent profile NAME
       purrmit agent draft [--interpret] [--json] < REQUEST_FILE
       purrmit agent draft --interpret --json --evidence < REQUEST_FILE

Human commands use ~/.agent-security by default.
Live GitHub App mode requires all three GitHub IDs and the Docker runtime options.
`

func main() {
	args := os.Args[1:]
	ctx := context.Background()
	var stop context.CancelFunc
	// The vault reads from a pipe and relies on default signal termination.
	if len(args) == 0 || args[0] != "vault" {
		ctx, stop = signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	}
	err := runContext(ctx, args, os.Stdout)
	if stop != nil {
		stop()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string, out io.Writer) error {
	return runContext(context.Background(), args, out)
}

func runContext(ctx context.Context, args []string, out io.Writer) error {
	if len(args) == 0 {
		_, err := io.WriteString(out, usage)
		return err
	}
	switch args[0] {
	case "vault":
		return runVault(args[1:], os.Stdin, out, vault.Store{})
	case "agent":
		if len(args) > 1 {
			switch args[1] {
			case "profile":
				return agenthost.RunProfile(ctx, args[2:], out)
			case "draft":
				return runAgentDraft(ctx, args[2:], os.Stdin, out, permissiondraft.Review, permissiondraft.Interpret)
			}
		}
		return agenthost.RunModels(ctx, args[1:], out)
	case "demo":
		return runDemo(args[1:], out)
	case "--state", "serve", "plan", "grant", "receipt":
		return runHuman(ctx, args, out)
	case "worker":
		if len(args) != 2 {
			return errors.New("expected worker ROLE")
		}
		watchdog := time.AfterFunc(35*time.Second, func() { os.Exit(1) })
		defer watchdog.Stop()
		return worker.Run(args[1], os.Stdin, out)
	case "help", "-h", "--help":
		if len(args) != 1 {
			return fmt.Errorf("unexpected arguments %q", args)
		}
		_, err := io.WriteString(out, usage)
		return err
	case "version", "--version":
		if len(args) != 1 {
			return fmt.Errorf("unexpected arguments %q", args)
		}
		_, err := fmt.Fprintln(out, version)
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
