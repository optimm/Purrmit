package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"agent-security/internal/control"
	"agent-security/internal/launcher"
	"agent-security/internal/plan"
	"agent-security/internal/transport"
)

const serveOp = "serve"

type humanCommand struct {
	state   string
	request control.Request
	runtime launcher.Docker
}

func runHuman(ctx context.Context, args []string, out io.Writer) error {
	command, err := parseHuman(args)
	if err != nil {
		return err
	}
	dir, request := command.state, command.request
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return fmt.Errorf("pass --state DIR when the home directory is unavailable: %w", err)
		}
		dir = filepath.Join(home, ".agent-security")
	}
	dir, err = filepath.Abs(dir)
	if err != nil {
		return fmt.Errorf("resolve state directory: %w", err)
	}
	if request.Op == serveOp {
		resource := plan.Resource{Repo: request.Repo, PR: request.PR}
		runtimeCtx, cancelRuntime := context.WithCancel(ctx)
		defer cancelRuntime()
		var service *control.Service
		err := transport.ServeWithShutdown(ctx, dir, func(human string) (func(control.Request) (control.Response, error), error) {
			var err error
			service, err = control.New(dir, human, resource, time.Now)
			if err != nil {
				return nil, err
			}
			if command.runtime.Image != "" {
				if err := service.EnableRuntime(runtimeCtx, command.runtime); err != nil {
					return nil, err
				}
			}
			if _, err := fmt.Fprintf(out, "Starting broker for %s PR #%d as %s. Run plan preview in a second terminal. Press Ctrl-C to stop.\n", resource.Repo, resource.PR, human); err != nil {
				return nil, fmt.Errorf("write startup message: %w", err)
			}
			return service.Handle, nil
		}, func() {
			cancelRuntime()
			if service != nil {
				service.Wait()
			}
		})
		if errors.Is(err, context.Canceled) && ctx.Err() != nil {
			return nil
		}
		if err != nil {
			return fmt.Errorf("serve: %w", err)
		}
		return nil
	}
	response, err := transport.Call(ctx, dir, request)
	if err != nil {
		return fmt.Errorf("%s: %w", request.Op, err)
	}
	return printResponse(out, command.state, request, response)
}

func parseHuman(args []string) (humanCommand, error) {
	var command humanCommand
	if len(args) > 0 && args[0] == "--state" {
		if len(args) < 2 || !validOperand(args[1]) {
			return humanCommand{}, errors.New("expected --state DIR before the command")
		}
		command.state, args = args[1], args[2:]
	}
	if len(args) == 0 {
		return humanCommand{}, errors.New("expected serve, plan, grant or receipt")
	}
	request, err := parseHumanCommand(args[0], args[1:], &command.runtime)
	command.request = request
	return command, err
}

func parseHumanCommand(command string, args []string, runtime *launcher.Docker) (control.Request, error) {
	switch command {
	case serveOp:
		return parseResource(serveOp, args, runtime)
	case "plan":
		if len(args) > 0 {
			switch args[0] {
			case control.OpPreview:
				return parseResource(control.OpPreview, args[1:], nil)
			case control.OpApprove, control.OpReject:
				return parseDecision(args[0], args[1:])
			}
		}
		return control.Request{}, errors.New("expected plan preview, plan approve or plan reject")
	case "grant":
		if len(args) == 2 && validOperand(args[1]) {
			switch args[0] {
			case control.OpRun, control.OpRevoke:
				return control.Request{Op: args[0], GrantID: args[1]}, nil
			}
		}
		return control.Request{}, errors.New("expected grant run GRANT_ID or grant revoke GRANT_ID")
	case "receipt":
		if len(args) == 2 && args[0] == "show" && validOperand(args[1]) {
			return control.Request{Op: control.OpReceipt, GrantID: args[1]}, nil
		}
		return control.Request{}, errors.New("expected receipt show GRANT_ID")
	default:
		return control.Request{}, fmt.Errorf("unknown human command %q", command)
	}
}

func parseResource(op string, args []string, runtime *launcher.Docker) (control.Request, error) {
	request := control.Request{Op: op}
	var pr, cap string
	flags := flag.NewFlagSet(op, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.StringVar(&request.Repo, "repo", "", "GitHub repository as OWNER/REPO")
	flags.StringVar(&pr, "pr", "", "pull request number")
	if runtime == nil {
		flags.DurationVar(&request.Duration, "duration", 0, "approval window")
		flags.StringVar(&cap, "cap", "", "shared upstream request cap")
		flags.BoolVar(&request.Checks, "checks", false, "include permission to list checks")
	} else {
		flags.StringVar(&runtime.Image, "runtime-image", "", "local Docker image ID")
		flags.StringVar(&runtime.Socket, "docker-socket", "", "absolute path to a Docker Unix socket")
	}
	if err := flags.Parse(args); err != nil {
		return control.Request{}, fmt.Errorf("%s: %w", op, err)
	}
	if flags.NArg() > 0 {
		return control.Request{}, fmt.Errorf("%s: unexpected arguments %q", op, flags.Args())
	}
	var runtimeConfigured bool
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "runtime-image" || f.Name == "docker-socket" {
			runtimeConfigured = true
		}
	})
	if runtimeConfigured {
		if runtime.Image == "" || runtime.Socket == "" {
			return control.Request{}, errors.New("serve requires --runtime-image and --docker-socket together")
		}
		if err := runtime.Validate(); err != nil {
			return control.Request{}, err
		}
	}
	prNumber, err := strconv.Atoi(pr)
	if err != nil || !validOperand(request.Repo) || prNumber <= 0 {
		return control.Request{}, fmt.Errorf("%s requires --repo OWNER/REPO and a positive --pr NUMBER", op)
	}
	request.PR = prNumber
	if op == control.OpPreview {
		capNumber, err := strconv.Atoi(cap)
		if err != nil || request.Duration <= 0 || capNumber <= 0 {
			return control.Request{}, errors.New("plan preview requires positive --duration DURATION and --cap COUNT")
		}
		request.Cap = capNumber
	}
	return request, nil
}

func parseDecision(op string, args []string) (control.Request, error) {
	if len(args) != 3 || args[1] != "--digest" {
		return control.Request{}, fmt.Errorf("expected plan %s VERSION --digest SHA256", op)
	}
	version, err := strconv.Atoi(args[0])
	if err != nil || version <= 0 {
		return control.Request{}, fmt.Errorf("plan %s requires a positive version number", op)
	}
	digest := args[2]
	if !validDigest(digest) {
		return control.Request{}, fmt.Errorf("plan %s requires a 64-character lowercase SHA-256 digest", op)
	}
	return control.Request{Op: op, Version: version, Digest: digest}, nil
}

func validDigest(digest string) bool {
	return validHex(digest, 2*sha256.Size) && digest == strings.ToLower(digest)
}

func validHex(value string, length int) bool {
	if len(value) != length {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func validOperand(value string) bool {
	return value != "" && !strings.HasPrefix(value, "-")
}
