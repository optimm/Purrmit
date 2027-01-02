package control

import (
	"errors"
	"io"
	"slices"
	"sync/atomic"
	"time"

	"github.com/optimm/Purrmit/internal/broker"
	"github.com/optimm/Purrmit/internal/mcp"
	"github.com/optimm/Purrmit/internal/plan"
)

type runtimeBinding struct {
	service   *Service
	job       *runtimeJob
	approved  plan.Plan
	session   broker.Session
	scope     mcp.Scope
	children  []runtimeReader
	delegated int
	read      bool
	proposal  *plan.Preview
	failure   error
}

type runtimeExchange struct {
	proposal  *plan.Preview
	err       error
	delivered bool
}

func (s *Service) launchRole(binding *runtimeBinding) (*plan.Preview, error) {
	job, session, role := binding.job, binding.session, binding.scope.Role
	defer session.Close()
	if job.ctx.Err() != nil {
		return nil, errRuntimeLauncher
	}
	if err := job.activeGrant(); err != nil {
		return nil, err
	}
	var attached, duplicate atomic.Bool
	handled := make(chan runtimeExchange, 1)
	launchErr := s.runner.Run(job.ctx, role, func(input io.Reader, output io.Writer) error {
		if !attached.CompareAndSwap(false, true) {
			duplicate.Store(true)
			return errRuntimeProtocol
		}
		result := binding.exchange(input, output)
		session.Close()
		handled <- result
		if result.delivered {
			// Let the relay finish forwarding the terminal decision.
			return nil
		}
		return result.err
	})
	attached.Store(true)
	if duplicate.Load() {
		return nil, errRuntimeProtocol
	}
	var result runtimeExchange
	select {
	case result = <-handled:
		if result.err != nil {
			return nil, result.err
		}
	default:
		return nil, errRuntimeLauncher
	}
	if launchErr != nil || job.ctx.Err() != nil {
		return nil, errRuntimeLauncher
	}
	if result.proposal != nil {
		return result.proposal, nil
	}

	s.mu.Lock()
	status := s.runs[job.version]
	status.Roles = append(status.Roles, role)
	s.mu.Unlock()
	return nil, nil
}

func (b *runtimeBinding) exchange(input io.Reader, output io.Writer) runtimeExchange {
	if input == nil || output == nil {
		return runtimeExchange{err: errRuntimeProtocol}
	}
	err := mcp.Serve(b.job.ctx, input, output, b.scope, b.handle)
	delivered := errors.Is(err, mcp.ErrDenied)
	switch {
	case b.failure != nil:
		return runtimeExchange{err: b.failure, delivered: delivered}
	case delivered:
		if b.proposal != nil {
			return runtimeExchange{proposal: b.proposal, delivered: true}
		}
		return runtimeExchange{err: errRuntimeBroker, delivered: true}
	case err != nil:
		return runtimeExchange{err: errRuntimeProtocol}
	case b.scope.Role == plan.Coordinator && b.delegated == len(b.children), b.read:
		return runtimeExchange{}
	default:
		return runtimeExchange{err: errRuntimeProtocol}
	}
}

func (b *runtimeBinding) handle(call mcp.Call) mcp.Result {
	if result := b.checkActive(); result.Decision != "" {
		return result
	}
	result := b.dispatch(call)
	if blocked := b.checkActive(); blocked.Decision != "" {
		return blocked
	}
	return result
}

func (b *runtimeBinding) checkActive() mcp.Result {
	if err := b.job.activeGrant(); err != nil {
		b.failure = err
		return mcp.Result{Decision: broker.Denied, Reason: err.Error()}
	}
	if b.job.ctx.Err() != nil {
		b.failure = errRuntimeLauncher
		return mcp.Result{Decision: broker.Denied, Reason: "session_closed"}
	}
	return mcp.Result{}
}

func (b *runtimeBinding) dispatch(call mcp.Call) mcp.Result {
	switch call.Name {
	case "actions.discover":
		return mcp.Result{Decision: broker.OK, Data: b.scope}
	case "plans.preview":
		if call.Checks != nil {
			return b.propose(call)
		}
		return mcp.Result{Decision: broker.OK, Data: map[string]any{
			"role": b.scope.Role, "repo": b.approved.Resource.Repo, "pr": b.approved.Resource.PR,
			"cap": b.approved.Cap, "deadline": b.approved.Deadline,
		}}
	case "grants.delegate":
		return b.delegate(call.Role)
	case "actions.call":
		return b.callAction(call)
	default:
		return mcp.Result{Decision: broker.Denied, Reason: "out_of_scope"}
	}
}

func (b *runtimeBinding) propose(call mcp.Call) mcp.Result {
	if b.scope.Role != plan.Coordinator || b.delegated != 0 {
		return mcp.Result{Decision: broker.Denied, Reason: "proposal_not_allowed"}
	}
	s := b.service
	if call.DurationSeconds <= 0 || call.DurationSeconds > int(s.policy.MaxDuration/time.Second) ||
		call.Cap <= 0 || call.Cap > s.policy.MaxCap {
		return mcp.Result{Decision: broker.Denied, Reason: "proposal_not_allowed"}
	}
	duration := time.Duration(call.DurationSeconds) * time.Second
	if b.approved.ProfileName != "" {
		// A replacement template with the same name cannot enlarge a running
		// grant's authority to request a follow-up.
		checks := slices.ContainsFunc(b.approved.Actions, func(action plan.Action) bool { return action.Name == plan.ChecksList })
		if (*call.Checks && !checks) || duration > b.approved.Duration || call.Cap > b.approved.Cap {
			return mcp.Result{Decision: broker.Denied, Reason: "proposal_not_allowed"}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if result := b.checkActive(); result.Decision != "" {
		return result
	}
	response, err := s.preview(Request{
		Op: OpPreview, Repo: b.approved.Resource.Repo, PR: b.approved.Resource.PR,
		Checks: *call.Checks, Duration: duration, Cap: call.Cap, ProfileName: b.approved.ProfileName,
	})
	if err != nil {
		if errors.Is(err, errHistory) {
			b.failure = errRuntimeLedger
			return mcp.Result{Decision: broker.Unknown, Reason: errRuntimeLedger.Error()}
		}
		return mcp.Result{Decision: broker.Denied, Reason: "proposal_not_allowed"}
	}
	b.proposal = response.Preview
	return mcp.Result{Decision: "needs_approval", Data: map[string]any{
		"version": b.proposal.Version, "digest": b.proposal.Digest,
	}}
}

func (b *runtimeBinding) delegate(role string) mcp.Result {
	i := slices.IndexFunc(b.children, func(child runtimeReader) bool { return child.role == role })
	if b.scope.Role != plan.Coordinator || i < 0 {
		return mcp.Result{Decision: broker.Denied, Reason: "out_of_scope"}
	}
	session, err := b.job.broker.Delegate(b.session, role)
	if err != nil {
		if err.Error() == errRuntimeLedger.Error() {
			b.failure = errRuntimeLedger
			return mcp.Result{Decision: broker.Unknown, Reason: errRuntimeLedger.Error()}
		}
		return mcp.Result{Decision: broker.Denied, Reason: "delegation_not_allowed"}
	}
	b.children[i].session = session
	b.delegated++
	return mcp.Result{Decision: broker.OK, Data: map[string]string{"role": role}}
}

func (b *runtimeBinding) callAction(call mcp.Call) mcp.Result {
	switch {
	case b.scope.Role == plan.Coordinator || call.Action != b.scope.Action:
		return mcp.Result{Decision: broker.Denied, Reason: "out_of_scope"}
	case b.read:
		return mcp.Result{Decision: broker.Denied, Reason: "read_already_completed"}
	}
	result := b.job.broker.Call(b.session, broker.Call{
		Action: b.scope.Action, Resource: b.approved.Resource, Key: call.Key,
	})
	if result.Reason == errRuntimeLedger.Error() {
		b.failure = errRuntimeLedger
	}
	reply := mcp.Result{Decision: result.Decision, Reason: result.Reason}
	if result.Decision == broker.OK {
		b.read = true
		reply.Data = projectedRead(result)
	}
	return reply
}

type runtimePR struct {
	Title *string `json:"title,omitempty"`
	Draft *bool   `json:"draft,omitempty"`
	Head  *string `json:"head,omitempty"`
}

type runtimeCheck struct {
	Name   *string `json:"name,omitempty"`
	Status *string `json:"status,omitempty"`
}

func projectedRead(result broker.Result) map[string]any {
	if result.PR != nil {
		return map[string]any{"pr": (*runtimePR)(result.PR)}
	}
	checks := make([]runtimeCheck, len(result.Checks))
	for i, check := range result.Checks {
		checks[i] = runtimeCheck(check)
	}
	return map[string]any{"checks": checks}
}
