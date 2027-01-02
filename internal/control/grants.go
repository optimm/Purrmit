package control

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"

	"github.com/optimm/Purrmit/internal/broker"
	"github.com/optimm/Purrmit/internal/ledger"
	"github.com/optimm/Purrmit/internal/ledger/sqlite"
	"github.com/optimm/Purrmit/internal/plan"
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

func (s *Service) openVerifiedGrant(version int) (*sqlite.Store, plan.Plan, error) {
	want, ok := s.grants[version]
	if !ok {
		return nil, plan.Plan{}, errGrant
	}
	store, record, approved, err := s.openGrant(version)
	if err != nil {
		return nil, plan.Plan{}, err
	}
	if record != want {
		return nil, plan.Plan{}, errors.Join(errHistory, store.Close())
	}
	return store, approved, nil
}

func (s *Service) verifyLatestGrant() error {
	if s.state.Approved.Version == 0 {
		return nil
	}
	if s.job != nil && s.job.version == s.state.Approved.Version {
		_, err := s.job.broker.Receipt()
		return err
	}
	store, _, err := s.openVerifiedGrant(s.state.Approved.Version)
	if err != nil {
		return err
	}
	return store.Close()
}

func (s *Service) grant(req Request) (Response, error) {
	version := grantVersion(req.GrantID)
	summary, err := s.readGrant(version, req.Op == OpRevoke)
	if err != nil {
		if err != errGrant {
			s.blocked = true
		}
		return Response{}, errGrant
	}
	return Response{Receipt: &summary.Receipt, Run: summary.Run}, nil
}

func (s *Service) readGrant(version int, revoke bool) (summary GrantSummary, err error) {
	var b *broker.Broker
	if s.job != nil && s.job.version == version {
		if revoke {
			defer s.job.cancel()
		}
		b, summary.HumanOnly = s.job.broker, s.job.humanOnly
	} else {
		store, approved, openErr := s.openVerifiedGrant(version)
		if openErr != nil {
			return GrantSummary{}, openErr
		}
		defer func() { err = errors.Join(err, store.Close()) }()
		b, summary.HumanOnly = s.newBroker(store), plan.IsHumanOnly(approved)
	}
	receipt, err := s.readOrRevoke(b, revoke)
	if err != nil {
		return GrantSummary{}, err
	}
	summary.Receipt = receipt
	summary.Run = s.runStatus(version, receipt.RuntimeUsed)
	return summary, nil
}

func (s *Service) readOrRevoke(b *broker.Broker, revoke bool) (ledger.Receipt, error) {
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
