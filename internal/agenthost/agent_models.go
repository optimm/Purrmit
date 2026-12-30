package agenthost

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"agent-security/internal/agentactivity"
	"agent-security/internal/agentprofile"
	"agent-security/internal/credentialpolicy"
	"agent-security/internal/mcp"
	"agent-security/internal/vault"
)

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
			cap, err := strconv.ParseUint(args[i+1], 10, 8)
			if grant.cap != 0 || err != nil || cap < 1 || cap > 10 {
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
	var requirement string
	if grant.requiresTouchID() {
		requirement = "Touch ID is required after you select Allow.\n\n"
	}
	if profile, ok := grant.apiProfile(); ok {
		projection := "The connected stdio client will receive the HTTP status code."
		if profile.Field != "" {
			projection = fmt.Sprintf("The connected stdio client will receive the HTTP status code and, on success, the scalar value of JSON field %q.", profile.Field)
		}
		return requirement + fmt.Sprintf("Agent profile: %s\nVerified launcher: %s (direct parent)\nKeychain vault name: %s\n\nAllow api.read up to %d time(s) within %s.\n%s %s\n\n%s\n\nPurrmit will send this key to the server at the displayed URL.",
			profile.Name, grant.profile.launcherLabel(), grant.name, grant.cap, grant.duration, profile.Method, profile.Endpoint, projection)
	}
	message := fmt.Sprintf("Keychain vault name: %s\n\nAllow openai.models.list (GET https://api.openai.com/v1/models) up to %d time(s) within %s.\n\nPurrmit will send this key to OpenAI. Select only a dedicated OpenAI key.", grant.name, grant.cap, grant.duration)
	if grant.profile != nil {
		return requirement + fmt.Sprintf("Agent profile: %s\nVerified launcher: %s (direct parent)\n\n%s\n\nThe connected stdio client will receive OpenAI model IDs.",
			grant.profile.snapshot.Name, grant.profile.launcherLabel(), message)
	}
	return message + "\n\nThe connected stdio client will receive OpenAI model IDs. The client's identity is unverified."
}

func (grant agentGrant) requiresTouchID() bool {
	return grant.profile != nil && grant.profile.snapshot.RequireTouchID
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
type touchIDAuthentication func(context.Context, string) bool
type actionOpen func(agentGrant) (actionReader, error)
type credentialPolicyLoad func(string) (*credentialpolicy.Policy, error)

const touchIDTimeout = 30 * time.Second

// RunModels serves a manually scoped model-list session over stdio.
func RunModels(ctx context.Context, args []string, out io.Writer) error {
	grant, err := parseModelGrant(args)
	if err != nil {
		return err
	}
	return serveLocalAgent(ctx, grant, out)
}

func serveAgentSession(ctx context.Context, grant agentGrant, loadPolicy credentialPolicyLoad, in io.ReadCloser, out io.WriteCloser, audit io.Writer, approve agentApproval, authenticate touchIDAuthentication, open actionOpen) error {
	serveCtx, stop := context.WithCancel(ctx)
	defer stop()
	closeStreams := context.AfterFunc(serveCtx, func() {
		_ = in.Close()
		_ = out.Close()
	})
	defer closeStreams()
	session := agentSession{grant: grant, loadPolicy: loadPolicy, audit: audit, approve: approve, authenticate: authenticate, open: open}
	defer session.end()
	handle := func() mcp.Result {
		return session.call(serveCtx, stop)
	}
	var err error
	if profile, ok := grant.apiProfile(); ok {
		err = mcp.ServeAPIRead(serveCtx, in, out, profile.Field != "", handle)
	} else {
		err = mcp.ServeModels(serveCtx, in, out, grant.profile != nil, handle)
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
	grant        agentGrant
	loadPolicy   credentialPolicyLoad
	audit        io.Writer
	approve      agentApproval
	authenticate touchIDAuthentication
	open         actionOpen
	grantCtx     context.Context
	stopGrant    context.CancelCauseFunc
	stopDeadline context.CancelFunc
	stopExpiry   func() bool
	watchDone    chan struct{}
	id           string
	reader       actionReader
	attempts     int
	closedFor    string
}

func (s *agentSession) closeReader() {
	if s.reader != nil {
		s.reader.Close()
		s.reader = nil
	}
}

func (s *agentSession) start(ctx context.Context, stop context.CancelFunc) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	deadline := time.Now().Add(s.grant.duration)
	expiryCtx, stopDeadline := context.WithDeadlineCause(ctx, deadline, agentactivity.ErrExpired)
	s.stopDeadline = stopDeadline
	s.grantCtx, s.stopGrant = context.WithCancelCause(expiryCtx)
	s.stopExpiry = context.AfterFunc(s.grantCtx, stop)
	metadata := agentactivity.Session{
		Agent: "unverified", Credential: s.grant.name, Action: agentprofile.ActionModelsList,
		Method: "GET", Cap: s.grant.cap, ExpiresAt: deadline,
	}
	if s.grant.profile != nil {
		metadata.Agent = s.grant.profile.snapshot.Agent
		metadata.Profile = s.grant.profile.snapshot.Name
	}
	if profile, ok := s.grant.apiProfile(); ok {
		metadata.Action, metadata.Method = profile.Action, profile.Method
	}
	id, err := agentactivity.Start(metadata)
	if err != nil {
		return err
	}
	s.id = id
	s.watchDone = make(chan struct{})
	go s.watch()
	return nil
}

func (s *agentSession) watch() {
	defer close(s.watchDone)
	ticker := time.NewTicker(300 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-s.grantCtx.Done():
			return
		case <-ticker.C:
			err := agentactivity.Check(s.id)
			// Finish can make the session terminal before MCP writes its last response.
			if errors.Is(err, agentactivity.ErrExhausted) || errors.Is(err, agentactivity.ErrDenied) {
				return
			}
			if err != nil {
				s.stopGrant(err)
				return
			}
		}
	}
}

func (s *agentSession) end() {
	reason := s.closedFor
	if s.grantCtx != nil {
		if s.grantCtx.Err() != nil {
			reason = activityReason(context.Cause(s.grantCtx))
		}
		s.stopExpiry()
		s.stopGrant(nil)
		s.stopDeadline()
	}
	s.closeReader()
	if s.watchDone == nil {
		return
	}
	<-s.watchDone
	switch reason {
	case "expired", "interrupted", "vault_unavailable", "launcher_unverified", "profile_unavailable", "profile_changed", "activity_unavailable", agentactivity.ReasonPolicyDenied:
	default:
		reason = "disconnected"
	}
	_ = agentactivity.End(s.id, reason)
}

func (s *agentSession) call(ctx context.Context, stop context.CancelFunc) mcp.Result {
	if s.closedFor != "" {
		return s.deny(s.closedFor)
	}
	if s.grantCtx == nil {
		if !s.accessCurrent(true) {
			return s.deny(s.closedFor)
		}
		if !s.approve(ctx, s.grant) || ctx.Err() != nil {
			s.closedFor = "approval_denied"
			return s.deny(s.closedFor)
		}
		if !s.accessCurrent(s.grant.requiresTouchID()) {
			return s.deny(s.closedFor)
		}
		if s.grant.requiresTouchID() {
			if !s.confirmTouchID(ctx) {
				s.closedFor = "approval_denied"
				return s.deny(s.closedFor)
			}
			if !s.accessCurrent(true) {
				return s.deny(s.closedFor)
			}
		}
		if err := s.start(ctx, stop); err != nil {
			return s.deny(activityReason(err))
		}
		if s.grantCtx.Err() != nil {
			return s.deny(s.cancellationReason())
		}
		if err := agentactivity.Check(s.id); err != nil {
			return s.deny(activityReason(err))
		}
		if !s.accessCurrent(true) {
			return s.deny(s.closedFor)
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
	if !s.accessCurrent(true) {
		return s.deny(s.closedFor)
	}
	if s.grantCtx.Err() != nil {
		return s.deny(s.cancellationReason())
	}
	if err := agentactivity.Begin(s.id); err != nil {
		return s.deny(activityReason(err))
	}
	s.attempts++
	var data []string
	var err error
	if s.grantCtx.Err() == nil && s.accessCurrent(false) {
		data, err = s.reader.Read(s.grantCtx)
		_, isAPI := s.grant.apiProfile()
		s.accessCurrent(isAPI)
	}
	reason := s.closedFor
	if s.grantCtx.Err() != nil {
		reason = s.cancellationReason()
	} else if reason == "" && err != nil {
		reason = "upstream_unavailable"
	}
	if reason == "revoked" || reason == "activity_unavailable" {
		return s.deny(reason)
	}
	if finishErr := agentactivity.Finish(s.id, reason == "", reason); finishErr != nil {
		return s.deny(activityReason(finishErr))
	}
	if reason != "" {
		return s.deny(reason)
	}
	if s.attempts == s.grant.cap {
		s.closedFor = "cap_exhausted"
		s.closeReader()
	}
	if s.grantCtx.Err() != nil {
		return s.deny(s.cancellationReason())
	}
	s.log("allowed", "")
	return mcp.Result{Decision: "allowed", Data: data}
}

func (s *agentSession) confirmTouchID(ctx context.Context) bool {
	ctx, stop := context.WithTimeout(ctx, touchIDTimeout)
	defer stop()
	deadline, _ := ctx.Deadline()
	return s.authenticate != nil && ctx.Err() == nil &&
		s.authenticate(ctx, s.grant.profile.snapshot.Name) && ctx.Err() == nil && time.Now().Before(deadline)
}

// A configured policy also requires a current managed profile at checkpoints
// where an ungoverned grant does not normally reverify its profile.
func (s *agentSession) accessCurrent(checkProfile bool) bool {
	policy, err := s.loadPolicy(s.grant.name)
	if err != nil || (policy != nil && !s.grant.matchesPolicy(policy)) {
		s.closedFor = agentactivity.ReasonPolicyDenied
		s.closeReader()
		return false
	}
	if s.grant.profile == nil || (!checkProfile && policy == nil) {
		return true
	}
	if reason := s.grant.profile.denial(); reason != "" {
		s.closedFor = reason
		s.closeReader()
		return false
	}
	return true
}

func (grant agentGrant) matchesPolicy(policy *credentialpolicy.Policy) bool {
	if grant.profile == nil || policy.Credential != grant.name {
		return false
	}
	profile := grant.profile.snapshot
	switch policy.Agent {
	case agentprofile.AgentCodex, agentprofile.AgentClaude:
		if policy.Agent != profile.Agent {
			return false
		}
	case credentialpolicy.AgentEither:
		if profile.Agent != agentprofile.AgentCodex && profile.Agent != agentprofile.AgentClaude {
			return false
		}
	default:
		return false
	}
	return policy.Action == profile.Action && grant.cap <= policy.Cap && grant.duration <= time.Duration(policy.Minutes)*time.Minute &&
		(!policy.RequireTouchID || profile.RequireTouchID)
}

func (s *agentSession) cancellationReason() string {
	return activityReason(context.Cause(s.grantCtx))
}

func activityReason(err error) string {
	switch {
	case errors.Is(err, agentactivity.ErrRevoked):
		return "revoked"
	case errors.Is(err, agentactivity.ErrExpired):
		return "expired"
	case errors.Is(err, agentactivity.ErrExhausted):
		return "cap_exhausted"
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return "interrupted"
	default:
		return "activity_unavailable"
	}
}

func (s *agentSession) deny(reason string) mcp.Result {
	s.closedFor = reason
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
