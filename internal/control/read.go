package control

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/optimm/Purrmit/internal/broker"
	"github.com/optimm/Purrmit/internal/plan"
)

// EnableHumanReads binds direct reads to the service lifetime.
func (s *Service) EnableHumanReads(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ctx == nil || ctx.Err() != nil || s.readCtx != nil {
		return errRuntime
	}
	s.readCtx = ctx
	return nil
}

func (s *Service) read(req Request) (Response, error) {
	s.mu.Lock()
	start, err := s.startJob(s.readCtx, req)
	s.mu.Unlock()
	if err != nil {
		return Response{}, err
	}
	job := start.job
	read, failure := start.read()
	start.session.Close()

	// Finalize under the same lock as revoke before making any data available.
	s.mu.Lock()
	defer s.mu.Unlock()
	defer close(job.done)
	defer job.cancel()
	s.job = nil
	receipt, err := job.broker.Receipt()
	if closeErr := job.store.Close(); closeErr != nil || err != nil || failure == errRuntimeLedger {
		s.blocked = true
		return Response{}, errHistory
	}
	if s.blocked {
		return Response{}, errHistory
	}
	if receipt.EndReason != "active" || job.ctx.Err() != nil || failure != nil {
		read = nil
	}
	return Response{Read: read, Receipt: &receipt}, nil
}

func (start *runtimeStart) read() (*HumanRead, error) {
	reply := &HumanRead{}
	actions := []string{plan.PRRead}
	if slices.ContainsFunc(start.approved.Actions, func(action plan.Action) bool { return action.Name == plan.ChecksList }) {
		actions = append(actions, plan.ChecksList)
	}
	for _, action := range actions {
		if err := start.job.ctx.Err(); err != nil {
			return nil, err
		}
		result := start.job.broker.Call(start.session, broker.Call{
			Action: action, Resource: start.approved.Resource, Key: "human-read-" + action,
		})
		if result.Reason == errRuntimeLedger.Error() {
			return nil, errRuntimeLedger
		}
		if result.Decision != broker.OK {
			return nil, errRuntimeBroker
		}
		if action == plan.PRRead {
			reply.PR = result.PR
		} else {
			reply.Checks = result.Checks
		}
	}
	return reply, nil
}

func (r HumanRead) MarshalJSON() ([]byte, error) {
	checks := make([]runtimeCheck, len(r.Checks))
	for i, check := range r.Checks {
		checks[i] = runtimeCheck(check)
	}
	return json.Marshal(struct {
		PR     *runtimePR     `json:"pr"`
		Checks []runtimeCheck `json:"checks,omitempty"`
	}{PR: (*runtimePR)(r.PR), Checks: checks})
}
