package control

import (
	"context"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/optimm/Purrmit/internal/broker"
	"github.com/optimm/Purrmit/internal/github"
	"github.com/optimm/Purrmit/internal/ledger/sqlite"
	"github.com/optimm/Purrmit/internal/plan"
)

var (
	errInvalidRequest = errors.New("invalid control request")
	errPolicy         = errors.New("request is outside the configured read policy")
	errProposal       = errors.New("proposal is unknown, stale, expired, or already decided")
	errGrant          = errors.New("grant is unavailable")
	errHistory        = errors.New("control grant history is unavailable")
	errHistoryMode    = errors.New("control state belongs to a different GitHub mode or App configuration. Use a separate --state directory")
	errControl        = errors.New("control operation failed")
	errRuntime        = errors.New("runtime is unavailable")
	errRuntimeBusy    = errors.New("a runtime job is already running")
	errRuntimeUsed    = errors.New("grant has already been used for a runtime job")
)

// PublicError returns only fixed messages that are safe for the control socket.
func PublicError(err error) string {
	switch err {
	case errInvalidRequest, errPolicy, errProposal, errGrant, errHistory, errRuntime, errRuntimeBusy, errRuntimeUsed:
		return err.Error()
	default:
		return errControl.Error()
	}
}

// ErrorFromPublic returns nil for messages outside the control error protocol.
func ErrorFromPublic(message string) error {
	for _, err := range []error{errInvalidRequest, errPolicy, errProposal, errGrant, errHistory, errRuntime, errRuntimeBusy, errRuntimeUsed, errControl} {
		if message == err.Error() {
			return err
		}
	}
	return nil
}

type Service struct {
	mu      sync.Mutex
	dir     string
	policy  plan.Policy
	now     func() time.Time
	plans   *plan.Store
	state   controlState
	grants  map[int]grantRecord
	blocked bool
	app     *github.AppConfig
	newApp  func(context.Context, github.AppConfig, plan.Resource, bool) (github.Adapter, error)

	runner  Runner
	runCtx  context.Context
	readCtx context.Context
	job     *runtimeJob
	runs    map[int]*RunStatus
}

// New opens the control service in a private directory already locked by the
// trusted transport. human must be the transport-verified local UID identity.
func New(dir, human string, resource plan.Resource, now func() time.Time) (*Service, error) {
	return newService(dir, human, resource, now, nil)
}

// NewWithGitHubApp binds this state directory to a host GitHub App configuration.
// It does not access credentials or connect to GitHub.
func NewWithGitHubApp(dir, human string, resource plan.Resource, now func() time.Time, app github.AppConfig) (*Service, error) {
	if app.AppID <= 0 || app.InstallationID <= 0 || app.RepositoryID <= 0 {
		return nil, errors.New("invalid GitHub App configuration")
	}
	return newService(dir, human, resource, now, &app)
}

func newService(dir, human string, resource plan.Resource, now func() time.Time, app *github.AppConfig) (*Service, error) {
	if err := sqlite.CheckAvailable(); err != nil {
		return nil, err
	}
	uidText, hasPrefix := strings.CutPrefix(human, "uid-")
	uid, err := strconv.ParseUint(uidText, 10, 32)
	if dir == "" || !hasPrefix || err != nil || uidText != strconv.FormatUint(uid, 10) {
		return nil, errors.New("invalid control service configuration")
	}
	if now == nil {
		now = time.Now
	}
	policy := readPolicy(human, resource)
	if err := plan.Validate(requestedPlan(policy, maxDuration, maxCap, true, false, time.Unix(0, 0)), policy); err != nil {
		return nil, errors.New("invalid control service resource")
	}
	s := &Service{dir: dir, policy: policy, now: now, app: app, newApp: github.NewApp}
	if err := s.restore(); err != nil {
		if err == errHistoryMode {
			return nil, err
		}
		return nil, errHistory
	}
	return s, nil
}

func (s *Service) Handle(req Request) (response Response, err error) {
	if !req.valid() {
		return Response{}, errInvalidRequest
	}
	defer func() {
		if err == nil && s.app != nil {
			app := *s.app
			response.GitHubApp = &app
		}
	}()
	if req.Op == OpRead {
		return s.read(req)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch req.Op {
	case OpPreview:
		return s.preview(req)
	case OpApprove:
		return s.approve(req)
	case OpReject:
		if err := s.plans.Reject(req.Version, req.Digest, s.policy.Human, s.policy, s.now()); err != nil {
			return Response{}, errProposal
		}
		return Response{Rejected: req.Version}, nil
	case OpRevoke, OpReceipt:
		return s.grant(req)
	case OpRun:
		return s.startRun(req)
	case OpOverview:
		return s.overview()
	case OpCreateProfile:
		return s.createProfile(*req.Profile)
	case OpDeleteProfile:
		return s.deleteProfile(req.ProfileName)
	default:
		return Response{}, errInvalidRequest
	}
}

func (r Request) valid() bool {
	switch r.Op {
	case OpPreview:
		return r == (Request{Op: r.Op, Repo: r.Repo, PR: r.PR, Duration: r.Duration, Cap: r.Cap, Checks: r.Checks, HumanOnly: r.HumanOnly, ProfileName: r.ProfileName}) &&
			r.Repo != "" && r.PR > 0 && r.Duration > 0 && r.Cap > 0 && (r.ProfileName == "" || plan.ValidProfileName(r.ProfileName))
	case OpApprove, OpReject:
		return r == (Request{Op: r.Op, Version: r.Version, Digest: r.Digest}) &&
			r.Version > 0 && validDigest(r.Digest)
	case OpRun, OpRead, OpRevoke, OpReceipt:
		return r == (Request{Op: r.Op, GrantID: r.GrantID}) && grantVersion(r.GrantID) > 0
	case OpOverview:
		return r == (Request{Op: OpOverview})
	case OpCreateProfile:
		return r == (Request{Op: r.Op, Profile: r.Profile}) && r.Profile != nil && plan.ValidProfileName(r.Profile.Name)
	case OpDeleteProfile:
		return r == (Request{Op: r.Op, ProfileName: r.ProfileName}) && plan.ValidProfileName(r.ProfileName)
	default:
		return false
	}
}

func validDigest(digest string) bool {
	if len(digest) != 64 || digest != strings.ToLower(digest) {
		return false
	}
	_, err := hex.DecodeString(digest)
	return err == nil
}

func grantVersion(id string) int {
	versionText, ok := strings.CutPrefix(id, "grant-")
	version, err := strconv.Atoi(versionText)
	if !ok || err != nil || version <= 0 || versionText != strconv.Itoa(version) {
		return 0
	}
	return version
}

func (s *Service) preview(req Request) (Response, error) {
	if s.blocked {
		return Response{}, errHistory
	}
	if (plan.Resource{Repo: req.Repo, PR: req.PR}) != s.policy.Resource ||
		req.Duration > s.policy.MaxDuration || req.Cap > s.policy.MaxCap || !s.permitsProfilePreview(req) {
		return Response{}, errPolicy
	}
	if err := s.verifyLatestGrant(); err != nil {
		s.blocked = true
		return Response{}, errHistory
	}
	now := s.now()
	requested := requestedPlan(s.policy, req.Duration, req.Cap, req.Checks, req.HumanOnly, now)
	requested.ProfileName = req.ProfileName
	p, err := s.plans.Preview(requested, s.policy, now)
	if err != nil {
		return Response{}, errPolicy
	}
	next := s.state
	next.HighWater = p.Version
	if err := s.save(next); err != nil {
		s.blocked = true
		return Response{}, errHistory
	}
	return Response{Preview: &p}, nil
}

func (s *Service) approve(req Request) (Response, error) {
	if s.blocked {
		return Response{}, errHistory
	}
	if err := s.verifyLatestGrant(); err != nil {
		s.blocked = true
		return Response{}, errHistory
	}
	approval, err := s.plans.Approve(req.Version, req.Digest, s.policy.Human, s.policy, s.now())
	if err != nil {
		return Response{}, errProposal
	}
	// Keep the in-memory baseline private until the ledger and its index are
	// durable. A restart resolves an interrupted issuance from the intent.
	s.blocked = true
	next := s.state
	next.Issuing = plan.VersionRef{Version: req.Version, Digest: req.Digest}
	if err := s.save(next); err != nil {
		return Response{}, errHistory
	}
	receipt, err := s.issue(req.Version, approval)
	if err != nil {
		return Response{}, errHistory
	}
	next.Approved = next.Issuing
	next.Issuing = plan.VersionRef{}
	if err := s.save(next); err != nil {
		return Response{}, errHistory
	}
	s.grants[req.Version] = grantRecord{ref: next.Approved, baseline: approval.Baseline()}
	s.blocked = false
	return Response{Receipt: &receipt}, nil
}

func (s *Service) newBroker(store *sqlite.Store) *broker.Broker {
	return broker.New(store, disabledGitHub{}, func() plan.Policy { return s.policy }, s.now)
}

type disabledGitHub struct{}

func (disabledGitHub) Do(github.Request) (github.Response, error) {
	return github.Response{}, errors.New("upstream dispatch is disabled")
}
