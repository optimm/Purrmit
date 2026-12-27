package control

import (
	"context"
	"errors"
	"io"
	"slices"
	"time"

	"agent-security/internal/broker"
	"agent-security/internal/github"
	"agent-security/internal/ledger/sqlite"
	"agent-security/internal/mcp"
	"agent-security/internal/plan"
)

const (
	maxRuntime  = 30 * time.Second
	offlineHead = "0123456789abcdef0123456789abcdef01234567"
)

var (
	errRuntimeLauncher = errors.New("launcher_failed")
	errRuntimeProtocol = errors.New("invalid_worker_protocol")
	errRuntimeBroker   = errors.New("broker_denied")
	errRuntimeLedger   = errors.New("ledger_unavailable")
	errRuntimeExpired  = errors.New("expired")
	errRuntimeRevoked  = errors.New("revoked")
)

// Runner attaches a fresh isolated worker to handle. Run waits for handle to
// return and worker exit, and closes the pipes on cancellation or early exit.
type Runner interface {
	Run(ctx context.Context, role string, handle func(io.Reader, io.Writer) error) error
}

type runtimeJob struct {
	version int
	ctx     context.Context
	cancel  context.CancelFunc
	done    chan struct{}
	store   *sqlite.Store
	broker  *broker.Broker
}

// EnableRuntime enables the workload for this service's lifetime.
func (s *Service) EnableRuntime(ctx context.Context, runner Runner) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ctx == nil || ctx.Err() != nil || runner == nil || s.runner != nil {
		return errRuntime
	}
	s.runCtx, s.runner = ctx, runner
	s.runs = make(map[int]*RunStatus)
	return nil
}

// Wait drains the runtime job. The service owner stops accepting new control
// requests and cancels the context passed to EnableRuntime during shutdown.
func (s *Service) Wait() {
	s.mu.Lock()
	job := s.job
	s.mu.Unlock()
	if job != nil {
		<-job.done
	}
}

func (s *Service) startRun(req Request) (Response, error) {
	if s.runner == nil || s.runCtx.Err() != nil {
		return Response{}, errRuntime
	}
	if s.blocked {
		return Response{}, errHistory
	}
	if s.job != nil {
		return Response{}, errRuntimeBusy
	}
	version := grantVersion(req.GrantID)
	store, approved, err := s.openVerifiedGrant(version)
	if err != nil {
		if err != errGrant {
			s.blocked = true
		}
		return Response{}, errGrant
	}
	keepOpen := false
	defer func() {
		if !keepOpen && store.Close() != nil {
			s.blocked = true
		}
	}()
	receipt, err := store.Receipt(s.now)
	if err != nil {
		s.blocked = true
		return Response{}, errGrant
	}
	if receipt.RuntimeUsed {
		return Response{}, errRuntimeUsed
	}
	remaining := approved.Deadline.Sub(s.now())
	if receipt.EndReason != "active" || remaining <= 0 {
		return Response{}, errGrant
	}
	ctx, cancel := context.WithTimeout(s.runCtx, min(maxRuntime, remaining))
	adapter, err := s.jobAdapter(ctx, approved)
	if err != nil {
		cancel()
		return Response{}, errRuntime
	}
	b := broker.New(store, adapter, func() plan.Policy { return s.policy }, s.now)
	coordinator, err := b.StartRun(ctx, s.policy.Human)
	if err != nil {
		cancel()
		return Response{}, errGrant
	}
	receipt.RuntimeUsed = true
	keepOpen = true
	job := &runtimeJob{version: version, ctx: ctx, cancel: cancel, done: make(chan struct{}), store: store, broker: b}
	s.job = job
	s.runs[version] = &RunStatus{State: "running", Roles: []string{}}
	go s.runJob(job, approved, coordinator)
	return Response{Receipt: &receipt, Run: s.runStatus(version, true)}, nil
}

func (s *Service) jobAdapter(ctx context.Context, approved plan.Plan) (github.Adapter, error) {
	if s.app == nil {
		return &offlineGitHub{resource: approved.Resource}, nil
	}
	checks := slices.ContainsFunc(approved.Actions, func(action plan.Action) bool { return action.Name == plan.ChecksList })
	return s.newApp(ctx, *s.app, approved.Resource, checks)
}

func (s *Service) runStatus(version int, used bool) *RunStatus {
	if saved := s.runs[version]; saved != nil {
		status := *saved
		status.Roles = slices.Clone(status.Roles)
		if status.Preview != nil {
			preview := *status.Preview
			preview.Plan = preview.Plan.Clone()
			preview.Diff = slices.Clone(preview.Diff)
			status.Preview = &preview
		}
		return &status
	}
	if used {
		return &RunStatus{State: "used", Roles: []string{}}
	}
	return nil
}

func (s *Service) runJob(job *runtimeJob, approved plan.Plan, coordinator broker.Session) {
	preview, failure := s.runRoles(job, approved, coordinator)

	s.mu.Lock()
	defer s.mu.Unlock()
	defer close(job.done)
	defer job.cancel()
	status := s.runs[job.version]
	status.Reason = runFailure(job, failure)
	if job.store.Close() != nil || failure == errRuntimeLedger || status.Reason == errRuntimeLedger.Error() {
		status.Reason = errRuntimeLedger.Error()
		s.blocked = true
	}
	status.State = "completed"
	if status.Reason != "" {
		status.State = "failed"
	} else if preview != nil {
		status.State = "needs_approval"
		status.Preview = preview
	}
	s.job = nil
}

func runFailure(job *runtimeJob, failure error) string {
	if err := job.activeGrant(); err != nil {
		return err.Error()
	}
	switch job.ctx.Err() {
	case context.DeadlineExceeded:
		return "timed_out"
	case context.Canceled:
		return "cancelled"
	}
	if failure != nil {
		return failure.Error()
	}
	return ""
}

func (job *runtimeJob) activeGrant() error {
	receipt, err := job.broker.Receipt()
	if err != nil {
		return errRuntimeLedger
	}
	switch receipt.EndReason {
	case "expired":
		return errRuntimeExpired
	case "revoked":
		return errRuntimeRevoked
	}
	return nil
}

type runtimeReader struct {
	role    string
	action  string
	session broker.Session
}

func (s *Service) runRoles(job *runtimeJob, approved plan.Plan, coordinator broker.Session) (*plan.Preview, error) {
	coord := runtimeBinding{service: s, job: job, approved: approved, session: coordinator,
		scope: mcp.Scope{Role: plan.Coordinator}}
	// Start the PR reader first so the broker has pinned the head before checks.
	for _, id := range []string{plan.PRReader, plan.CheckReader} {
		if i := slices.IndexFunc(approved.Roles, func(role plan.Role) bool { return role.ID == id }); i >= 0 {
			coord.children = append(coord.children, runtimeReader{role: id, action: approved.Roles[i].Perform[0]})
			coord.scope.Children = append(coord.scope.Children, id)
		}
	}
	defer func() {
		for _, child := range coord.children {
			child.session.Close()
		}
	}()
	preview, err := s.launchRole(&coord)
	if err != nil || preview != nil {
		return preview, err
	}
	for _, child := range coord.children {
		reader := runtimeBinding{job: job, approved: approved, session: child.session,
			scope: mcp.Scope{Role: child.role, Action: child.action, Children: []string{}}}
		if _, err := s.launchRole(&reader); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

type offlineGitHub struct {
	resource  plan.Resource
	readPR    bool
	readCheck bool
}

func (a *offlineGitHub) Do(req github.Request) (github.Response, error) {
	if req.Resource == a.resource && req.Page == 1 {
		switch req.Action {
		case plan.PRRead:
			if !a.readPR && req.Head == "" {
				a.readPR = true
				return github.Response{Title: "Offline review", Head: offlineHead}, nil
			}
		case plan.ChecksList:
			if a.readPR && !a.readCheck && req.Head == offlineHead {
				a.readCheck = true
				return github.Response{Head: offlineHead, Checks: []github.Check{{Name: "offline", Status: "completed"}}}, nil
			}
		}
	}
	return github.Response{}, errRuntimeBroker
}
