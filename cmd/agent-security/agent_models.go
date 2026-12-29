package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"agent-security/internal/agentprofile"
	"agent-security/internal/mcp"
	"agent-security/internal/vault"
)

const agentModelsUsage = `       purrmit agent models NAME --cap N --duration D`

type agentGrant struct {
	name     string
	cap      int
	duration time.Duration
	profile  *verifiedProfile
}

func parseModelGrant(args []string) (agentGrant, error) {
	invalid := errors.New("expected agent models NAME --cap N --duration D (cap 1–10, duration 1s–15m)")
	if len(args) != 6 || args[0] != "models" || !vault.ValidName(args[1]) {
		return agentGrant{}, invalid
	}
	grant := agentGrant{name: args[1]}
	for i := 2; i < len(args); i += 2 {
		switch args[i] {
		case "--cap":
			cap := positiveDecimal(args[i+1])
			if grant.cap != 0 || cap < 1 || cap > 10 {
				return agentGrant{}, invalid
			}
			grant.cap = int(cap)
		case "--duration":
			duration, err := time.ParseDuration(args[i+1])
			if grant.duration != 0 || err != nil || strings.HasPrefix(args[i+1], "+") || duration < time.Second || duration > 15*time.Minute {
				return agentGrant{}, invalid
			}
			grant.duration = duration
		default:
			return agentGrant{}, invalid
		}
	}
	return grant, nil
}

func (grant agentGrant) approvalMessage() string {
	if profile, ok := grant.apiProfile(); ok {
		projection := "The connected stdio client will receive the HTTP status code."
		if profile.Field != "" {
			projection = fmt.Sprintf("The connected stdio client will receive the HTTP status code and, on success, the scalar value of JSON field %q.", profile.Field)
		}
		return fmt.Sprintf("Agent profile: %s\nVerified launcher: OpenAI Codex CLI (direct parent)\nKeychain vault name: %s\n\nAllow api.read up to %d time(s) within %s.\n%s %s\n\n%s\n\nPurrmit will send this key to the server at the displayed URL.",
			profile.Name, grant.name, grant.cap, grant.duration, profile.Method, profile.Endpoint, projection)
	}
	message := fmt.Sprintf("Keychain vault name: %s\n\nAllow openai.models.list (GET https://api.openai.com/v1/models) up to %d time(s) within %s.\n\nPurrmit will send this key to OpenAI. Select only a dedicated OpenAI key.", grant.name, grant.cap, grant.duration)
	if grant.profile != nil {
		return fmt.Sprintf("Agent profile: %s\nVerified launcher: OpenAI Codex CLI (direct parent)\n\n%s\n\nThe connected stdio client will receive OpenAI model IDs.", grant.profile.snapshot.Name, message)
	}
	return message + "\n\nThe connected stdio client will receive OpenAI model IDs. The client's identity is unverified."
}

func (grant agentGrant) apiProfile() (agentprofile.Profile, bool) {
	if grant.profile != nil && grant.profile.snapshot.Action == agentprofile.ActionAPIRead {
		return grant.profile.snapshot, true
	}
	return agentprofile.Profile{}, false
}

type actionReader interface {
	Read(context.Context) ([]string, error)
	Close()
}

type agentApproval func(context.Context, agentGrant) bool
type actionOpen func(agentGrant) (actionReader, error)

func runAgentModels(ctx context.Context, args []string, out io.Writer) error {
	grant, err := parseModelGrant(args)
	if err != nil {
		return err
	}
	return serveLocalAgent(ctx, grant, out)
}

func serveAgentSession(ctx context.Context, grant agentGrant, in io.ReadCloser, out io.WriteCloser, audit io.Writer, approve agentApproval, open actionOpen) error {
	serveCtx, stop := context.WithCancel(ctx)
	defer stop()
	closeStreams := context.AfterFunc(serveCtx, func() {
		_ = in.Close()
		_ = out.Close()
	})
	defer closeStreams()
	session := agentSession{grant: grant, audit: audit, approve: approve, open: open}
	defer session.closeReader()
	defer func() {
		if session.stopExpiry != nil {
			session.stopExpiry()
			session.stopGrant()
		}
	}()
	handle := func() mcp.Result {
		return session.call(serveCtx, stop)
	}
	var err error
	if profile, ok := grant.apiProfile(); ok {
		err = mcp.ServeAPIRead(serveCtx, in, out, profile.Field != "", handle)
	} else {
		err = mcp.ServeModels(serveCtx, in, out, handle)
	}
	if serveCtx.Err() != nil || errors.Is(err, mcp.ErrDenied) {
		return nil
	}
	if err != nil {
		return errors.New("agent MCP session failed")
	}
	return nil
}

type agentSession struct {
	grant      agentGrant
	audit      io.Writer
	approve    agentApproval
	open       actionOpen
	grantCtx   context.Context
	stopGrant  context.CancelFunc
	stopExpiry func() bool
	reader     actionReader
	attempts   int
	closedFor  string
}

func (s *agentSession) closeReader() {
	if s.reader != nil {
		s.reader.Close()
		s.reader = nil
	}
}

func (s *agentSession) call(ctx context.Context, stop context.CancelFunc) mcp.Result {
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
		s.reader = openActionReader(s.grantCtx, s.grant, s.open)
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
	data, err := s.reader.Read(s.grantCtx)
	if s.attempts == s.grant.cap {
		s.closedFor = "cap_exhausted"
		s.closeReader()
	}
	if _, isAPI := s.grant.apiProfile(); isAPI && !s.profileCurrent() {
		return s.deny(s.closedFor)
	}
	if s.grantCtx.Err() != nil {
		return s.deny(s.cancellationReason())
	}
	if err != nil {
		return s.deny("upstream_unavailable")
	}
	s.log("allowed", "")
	return mcp.Result{Decision: "allowed", Data: data}
}

func (s *agentSession) profileCurrent() bool {
	if s.grant.profile == nil {
		return true
	}
	if reason := s.grant.profile.denial(); reason != "" {
		s.closedFor = reason
		s.closeReader()
		return false
	}
	return true
}

func (s *agentSession) cancellationReason() string {
	if errors.Is(s.grantCtx.Err(), context.DeadlineExceeded) {
		return "expired"
	}
	return "interrupted"
}

func (s *agentSession) deny(reason string) mcp.Result {
	s.log("denied", reason)
	return mcp.Result{Decision: "denied", Reason: reason}
}

func (s *agentSession) log(decision, reason string) {
	if reason == "" {
		reason = "none"
	}
	action := agentprofile.ActionModelsList
	if _, isAPI := s.grant.apiProfile(); isAPI {
		action = agentprofile.ActionAPIRead
	}
	_, _ = fmt.Fprintf(s.audit, "time=%s action=%s decision=%s reason=%s attempts=%d cap=%d\n",
		time.Now().UTC().Format(time.RFC3339Nano), action, decision, reason, s.attempts, s.grant.cap)
}

// Keychain access is synchronous. If the session ends while access is in
// progress, the opener retains ownership and closes any late reader.
func openActionReader(ctx context.Context, grant agentGrant, open actionOpen) actionReader {
	if ctx.Err() != nil {
		return nil
	}
	ready := make(chan actionReader)
	go func() {
		if ctx.Err() != nil {
			return
		}
		reader, err := open(grant)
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
