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

// EnableRuntime enables the offline workload for this service's lifetime.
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
	adapter := &offlineGitHub{resource: approved.Resource}
	b := broker.New(store, adapter, func() plan.Policy { return s.policy }, s.now)
	receipt, err := b.Receipt()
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

func (s *Service) runStatus(version int, used bool) *RunStatus {
	if saved := s.runs[version]; saved != nil {
		status := *saved
		status.Roles = slices.Clone(status.Roles)
		return &status
	}
	if used {
		return &RunStatus{State: "used", Roles: []string{}}
	}
	return nil
}

func (s *Service) runJob(job *runtimeJob, approved plan.Plan, coordinator broker.Session) {
	failure := s.runRoles(job, approved, coordinator)

	s.mu.Lock()
	defer s.mu.Unlock()
	defer close(job.done)
	defer job.cancel()
	status := s.runs[job.version]
	status.Reason = runFailure(job, failure)
	if job.store.Close() != nil || status.Reason == errRuntimeLedger.Error() {
		status.Reason = errRuntimeLedger.Error()
		s.blocked = true
	}
	status.State = "completed"
	if status.Reason != "" {
		status.State = "failed"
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

func (s *Service) runRoles(job *runtimeJob, approved plan.Plan, coordinator broker.Session) error {
	children := []runtimeReader{{role: plan.PRReader, action: plan.PRRead}}
	if slices.ContainsFunc(approved.Roles, func(role plan.Role) bool { return role.ID == plan.CheckReader }) {
		children = append(children, runtimeReader{role: plan.CheckReader, action: plan.ChecksList})
	}
	if err := s.launchRole(job, plan.Coordinator, coordinator, "DELEGATE\n", func() error {
		for i := range children {
			session, err := job.broker.Delegate(coordinator, children[i].role)
			if err != nil {
				return errRuntimeBroker
			}
			children[i].session = session
		}
		return nil
	}); err != nil {
		return err
	}
	for _, child := range children {
		err := s.launchRole(job, child.role, child.session, "CALL "+child.action+"\n", func() error {
			result := job.broker.Call(child.session, broker.Call{
				Action: child.action, Resource: approved.Resource, Key: "runtime-" + child.action,
			})
			if result.Decision != broker.OK {
				return errRuntimeBroker
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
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
