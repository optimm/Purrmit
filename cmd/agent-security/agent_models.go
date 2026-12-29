package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"agent-security/internal/mcp"
	"agent-security/internal/vault"
)

const agentModelsUsage = `       purrmit agent models NAME --cap N --duration D`

type modelGrant struct {
	name     string
	cap      int
	duration time.Duration
	profile  *modelProfile
}

func parseModelGrant(args []string) (modelGrant, error) {
	invalid := errors.New("expected agent models NAME --cap N --duration D (cap 1–10, duration 1s–15m)")
	if len(args) != 6 || args[0] != "models" || !vault.ValidName(args[1]) {
		return modelGrant{}, invalid
	}
	grant := modelGrant{name: args[1]}
	for i := 2; i < len(args); i += 2 {
		switch args[i] {
		case "--cap":
			cap := positiveDecimal(args[i+1])
			if grant.cap != 0 || cap < 1 || cap > 10 {
				return modelGrant{}, invalid
			}
			grant.cap = int(cap)
		case "--duration":
			duration, err := time.ParseDuration(args[i+1])
			if grant.duration != 0 || err != nil || strings.HasPrefix(args[i+1], "+") || duration < time.Second || duration > 15*time.Minute {
				return modelGrant{}, invalid
			}
			grant.duration = duration
		default:
			return modelGrant{}, invalid
		}
	}
	return grant, nil
}

func (grant modelGrant) approvalMessage() string {
	message := fmt.Sprintf("Keychain vault name: %s\n\nAllow openai.models.list (GET https://api.openai.com/v1/models) up to %d time(s) within %s.\n\nPurrmit will send this key to OpenAI. Select only a dedicated OpenAI key.", grant.name, grant.cap, grant.duration)
	if grant.profile != nil {
		return fmt.Sprintf("Agent profile: %s\nVerified launcher: OpenAI Codex CLI (direct parent)\n\n%s\n\nThe connected stdio client will receive OpenAI model IDs.", grant.profile.snapshot.Name, message)
	}
	return message + "\n\nThe connected stdio client will receive OpenAI model IDs. The client's identity is unverified."
}

type modelLister interface {
	ListModels(context.Context) ([]string, error)
	Close()
}

type modelApproval func(context.Context, modelGrant) bool
type modelOpen func(string) (modelLister, error)

func runAgentModels(ctx context.Context, args []string, out io.Writer) error {
	grant, err := parseModelGrant(args)
	if err != nil {
		return err
	}
	return serveLocalModels(ctx, grant, out)
}

func serveModelSession(ctx context.Context, grant modelGrant, in io.ReadCloser, out io.WriteCloser, audit io.Writer, approve modelApproval, open modelOpen) error {
	serveCtx, stop := context.WithCancel(ctx)
	defer stop()
	closeStreams := context.AfterFunc(serveCtx, func() {
		_ = in.Close()
		_ = out.Close()
	})
	defer closeStreams()
	session := modelSession{grant: grant, audit: audit, approve: approve, open: open}
	defer session.closeReader()
	defer func() {
		if session.stopExpiry != nil {
			session.stopExpiry()
			session.stopGrant()
		}
	}()
	err := mcp.ServeModels(serveCtx, in, out, func() mcp.Result {
		return session.call(serveCtx, stop)
	})
	if serveCtx.Err() != nil || errors.Is(err, mcp.ErrDenied) {
		return nil
	}
	if err != nil {
		return errors.New("agent models MCP session failed")
	}
	return nil
}

type modelSession struct {
	grant      modelGrant
	audit      io.Writer
	approve    modelApproval
	open       modelOpen
	grantCtx   context.Context
	stopGrant  context.CancelFunc
	stopExpiry func() bool
	reader     modelLister
	attempts   int
	closedFor  string
}

func (s *modelSession) closeReader() {
	if s.reader != nil {
		s.reader.Close()
		s.reader = nil
	}
}

func (s *modelSession) call(ctx context.Context, stop context.CancelFunc) mcp.Result {
	if s.closedFor != "" {
		return s.deny(s.closedFor)
	}
	if s.grantCtx == nil {
		if !s.profileCurrent() {
			return s.deny(s.closedFor)
		}
		if !s.approve(ctx, s.grant) || ctx.Err() != nil {
			s.closedFor = "approval_denied"
			return s.deny(s.closedFor)
		}
		s.grantCtx, s.stopGrant = context.WithTimeout(ctx, s.grant.duration)
		s.stopExpiry = context.AfterFunc(s.grantCtx, stop)
		if !s.profileCurrent() {
			return s.deny(s.closedFor)
		}
		if s.grantCtx.Err() != nil {
			return s.deny(s.cancellationReason())
		}
		s.log("approved", "")
		s.reader = openModelLister(s.grantCtx, s.grant.name, s.open)
		if s.grantCtx.Err() != nil {
			return s.deny(s.cancellationReason())
		}
		if s.reader == nil {
			s.closedFor = "vault_unavailable"
			return s.deny(s.closedFor)
		}
	}
	if !s.profileCurrent() {
		return s.deny(s.closedFor)
	}
	if s.grantCtx.Err() != nil {
		return s.deny(s.cancellationReason())
	}
	s.attempts++
	ids, err := s.reader.ListModels(s.grantCtx)
	if s.attempts == s.grant.cap {
		s.closedFor = "cap_exhausted"
		s.closeReader()
	}
	if s.grantCtx.Err() != nil {
		return s.deny(s.cancellationReason())
	}
	if err != nil {
		return s.deny("upstream_unavailable")
	}
	if ids == nil {
		ids = []string{}
	}
	s.log("allowed", "")
	return mcp.Result{Decision: "allowed", Data: ids}
}

func (s *modelSession) profileCurrent() bool {
	if s.grant.profile == nil {
		return true
	}
	s.closedFor = s.grant.profile.denial()
	if s.closedFor != "" {
		s.closeReader()
		return false
	}
	return true
}

func (s *modelSession) cancellationReason() string {
	if errors.Is(s.grantCtx.Err(), context.DeadlineExceeded) {
		return "expired"
	}
	return "interrupted"
}

func (s *modelSession) deny(reason string) mcp.Result {
	s.log("denied", reason)
	return mcp.Result{Decision: "denied", Reason: reason}
}

func (s *modelSession) log(decision, reason string) {
	if reason == "" {
		reason = "none"
	}
	_, _ = fmt.Fprintf(s.audit, "time=%s action=openai.models.list decision=%s reason=%s attempts=%d cap=%d\n",
		time.Now().UTC().Format(time.RFC3339Nano), decision, reason, s.attempts, s.grant.cap)
}

// Keychain access is synchronous. If the session ends while access is in
// progress, the opener retains ownership and closes any late reader.
func openModelLister(ctx context.Context, name string, open modelOpen) modelLister {
	if ctx.Err() != nil {
		return nil
	}
	ready := make(chan modelLister)
	go func() {
		if ctx.Err() != nil {
			return
		}
		reader, err := open(name)
		if err != nil && reader != nil {
			reader.Close()
			reader = nil
		}
		select {
		case ready <- reader:
		case <-ctx.Done():
			if reader != nil {
				reader.Close()
			}
		}
	}()
	select {
	case reader := <-ready:
		return reader
	case <-ctx.Done():
		return nil
	}
}
