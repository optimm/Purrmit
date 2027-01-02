package control

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/optimm/Purrmit/internal/github"
	"github.com/optimm/Purrmit/internal/plan"
)

const (
	stateFile = "control-state.json"
	stateSize = 4096
)

type controlState struct {
	Schema    int
	Human     string
	Resource  plan.Resource
	HighWater int
	Approved  plan.VersionRef
	Issuing   plan.VersionRef
	GitHubApp *github.AppConfig `json:",omitempty"`
	Profiles  []Profile         `json:",omitempty"`
}

type stateRecord struct {
	State    controlState
	Checksum [sha256.Size]byte
}

type grantRecord struct {
	ref      plan.VersionRef
	baseline plan.VersionRef
}

func (s *Service) restore() error {
	saved, err := readState(filepath.Join(s.dir, stateFile))
	newState := errors.Is(err, os.ErrNotExist)
	if newState {
		saved = controlState{Schema: 1, Human: s.policy.Human, Resource: s.policy.Resource, GitHubApp: s.app}
	} else if err != nil {
		return err
	}
	if saved.Schema != 1 || saved.Human != s.policy.Human || saved.Resource != s.policy.Resource ||
		saved.HighWater < 0 || !validRef(saved.Approved, saved.HighWater) || !validRef(saved.Issuing, saved.HighWater) ||
		(saved.Issuing.Version != 0 && saved.Issuing.Version <= saved.Approved.Version) {
		return errHistory
	}
	if (saved.GitHubApp == nil) != (s.app == nil) || (s.app != nil && *saved.GitHubApp != *s.app) {
		return errHistoryMode
	}
	if !s.validProfiles(saved.Profiles) {
		return errHistory
	}
	versions, err := s.ledgerVersions()
	if err != nil {
		return err
	}
	s.grants = make(map[int]grantRecord, len(versions))
	var last grantRecord
	var lastPlan plan.Plan
	committed := plan.VersionRef{}
	for _, version := range versions {
		if version > saved.Approved.Version && version != saved.Issuing.Version {
			return errHistory
		}
		store, record, approvedPlan, err := s.openGrant(version)
		if err != nil {
			return err
		}
		if err := store.Close(); err != nil {
			return err
		}
		if record.baseline != last.ref {
			return errHistory
		}
		last = record
		lastPlan = approvedPlan
		s.grants[version] = last
		if version == saved.Issuing.Version {
			if last.ref != saved.Issuing {
				return errHistory
			}
		} else {
			committed = last.ref
		}
	}
	if committed != saved.Approved {
		return errHistory
	}
	s.plans, err = plan.RestoreStore(saved.HighWater, last.ref, last.baseline, lastPlan)
	if err != nil {
		return err
	}
	if newState || saved.Issuing.Version != 0 {
		// The ledger rename is the issuance boundary. If it happened, the
		// matching ledger becomes the baseline. Otherwise discard the intent.
		saved.Approved = last.ref
		saved.Issuing = plan.VersionRef{}
		return s.save(saved)
	}
	s.state = saved
	return nil
}

func validRef(ref plan.VersionRef, highWater int) bool {
	return ref == (plan.VersionRef{}) || (ref.Version > 0 && ref.Version <= highWater && validDigest(ref.Digest))
}

func (s *Service) ledgerVersions() ([]int, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, err
	}
	versions := []int{}
	files := make(map[string]bool, len(entries))
	for _, entry := range entries {
		files[entry.Name()] = true
	}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, "grant-") {
			continue
		}
		if database, ok := strings.CutSuffix(name, "-journal"); ok && files[database] {
			continue // The ledger validates the associated rollback journal.
		}
		id, ok := strings.CutSuffix(name, ".sqlite")
		version := grantVersion(id)
		if !ok || version == 0 {
			return nil, errHistory
		}
		versions = append(versions, version)
	}
	slices.Sort(versions)
	return versions, nil
}

func readState(path string) (controlState, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return controlState{}, err
	}
	if !privateStateFile(info) || info.Size() > stateSize {
		return controlState{}, errHistory
	}
	file, err := os.Open(path)
	if err != nil {
		return controlState{}, errHistory
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(opened, info) || !privateStateFile(opened) {
		return controlState{}, errHistory
	}
	data, err := io.ReadAll(io.LimitReader(file, stateSize+1))
	if err != nil || len(data) > stateSize {
		return controlState{}, errHistory
	}
	var record stateRecord
	if err := json.Unmarshal(data, &record); err != nil {
		return controlState{}, errHistory
	}
	expected, err := encodeState(record.State)
	if err != nil || !bytes.Equal(data, expected) {
		return controlState{}, errHistory
	}
	return record.State, nil
}

func encodeState(state controlState) ([]byte, error) {
	data, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	return json.Marshal(stateRecord{State: state, Checksum: sha256.Sum256(data)})
}

func (s *Service) save(next controlState) error {
	data, err := encodeState(next)
	if err != nil {
		return err
	}
	if len(data) > stateSize {
		return errHistory
	}
	file, err := os.CreateTemp(s.dir, ".control-state-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(data)
	if err := errors.Join(writeErr, file.Sync(), file.Close()); err != nil {
		return err
	}
	if err := os.Rename(file.Name(), filepath.Join(s.dir, stateFile)); err != nil {
		return err
	}
	if err := syncDir(s.dir); err != nil {
		return err
	}
	s.state = next
	return nil
}

func syncDir(dir string) error {
	file, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(file.Sync(), file.Close())
}
