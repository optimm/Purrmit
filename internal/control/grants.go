package control

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"

	"agent-security/internal/ledger"
	"agent-security/internal/ledger/sqlite"
	"agent-security/internal/plan"
)

func (s *Service) grantPath(version int) string {
	return filepath.Join(s.dir, "grant-"+strconv.Itoa(version)+".sqlite")
}

func (s *Service) openGrant(version int) (*sqlite.Store, grantRecord, plan.Plan, error) {
	store, err := sqlite.OpenExisting(s.grantPath(version))
	if err != nil {
		return nil, grantRecord{}, plan.Plan{}, err
	}
	var record grantRecord
	var approvedPlan plan.Plan
	if err := store.Transaction(func(state *ledger.State) {
		root := state.Root
		if root == nil || root.ID != "grant-"+strconv.Itoa(version) || root.Version != version ||
			root.Approver != s.policy.Human || plan.Validate(root.Plan, s.policy) != nil ||
			plan.VerifyDigest(root.Plan, root.Version, root.Baseline, root.Digest) != nil {
			return
		}
		record = grantRecord{ref: plan.VersionRef{Version: root.Version, Digest: root.Digest}, baseline: root.Baseline}
		approvedPlan = root.Plan.Clone()
	}); err != nil {
		return nil, grantRecord{}, plan.Plan{}, errors.Join(err, store.Close())
	}
	if record == (grantRecord{}) {
		return nil, grantRecord{}, plan.Plan{}, errors.Join(errHistory, store.Close())
	}
	return store, record, approvedPlan, nil
}

func (s *Service) openVerifiedGrant(version int) (*sqlite.Store, error) {
	want, ok := s.grants[version]
	if !ok {
		return nil, errGrant
	}
	store, record, _, err := s.openGrant(version)
	if err != nil {
		return nil, err
	}
	if record != want {
		return nil, errors.Join(errHistory, store.Close())
	}
	return store, nil
}

func (s *Service) verifyLatestGrant() error {
	if s.state.Approved.Version == 0 {
		return nil
	}
	store, err := s.openVerifiedGrant(s.state.Approved.Version)
	if err != nil {
		return err
	}
	return store.Close()
}

func (s *Service) grant(req Request) (Response, error) {
	version := grantVersion(req.GrantID)
	store, err := s.openVerifiedGrant(version)
	if err != nil {
		if err != errGrant {
			s.blocked = true
		}
		return Response{}, errGrant
	}
	receipt, err := s.readOrRevoke(store, req.Op == OpRevoke)
	if err != nil {
		s.blocked = true
		return Response{}, errGrant
	}
	return Response{Receipt: &receipt}, nil
}

func (s *Service) readOrRevoke(store *sqlite.Store, revoke bool) (receipt ledger.Receipt, err error) {
	defer func() { err = errors.Join(err, store.Close()) }()
	b := s.newBroker(store)
	if revoke {
		if err := b.Revoke(s.policy.Human); err != nil {
			return ledger.Receipt{}, err
		}
	}
	return b.Receipt()
}

func (s *Service) issue(version int, approval plan.Approval) (ledger.Receipt, error) {
	stage, err := os.MkdirTemp(s.dir, ".grant-")
	if err != nil {
		return ledger.Receipt{}, err
	}
	defer os.RemoveAll(stage)
	stagedPath := filepath.Join(stage, "ledger.sqlite")
	store, err := sqlite.Create(stagedPath)
	if err != nil {
		return ledger.Receipt{}, err
	}
	b := s.newBroker(store)
	if _, err := b.Issue(approval); err != nil {
		return ledger.Receipt{}, errors.Join(err, store.Close())
	}
	receipt, receiptErr := b.Receipt()
	if err := errors.Join(receiptErr, store.Close()); err != nil {
		return ledger.Receipt{}, err
	}
	path := s.grantPath(version)
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		return ledger.Receipt{}, errHistory
	}
	// The transport holds the exclusive directory lock across publication.
	if err := os.Rename(stagedPath, path); err != nil {
		return ledger.Receipt{}, err
	}
	if err := syncDir(s.dir); err != nil {
		return ledger.Receipt{}, err
	}
	return receipt, nil
}
