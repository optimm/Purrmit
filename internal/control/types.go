// Package control implements the authenticated human control service.
package control

import (
	"time"

	"github.com/optimm/Purrmit/internal/broker"
	"github.com/optimm/Purrmit/internal/github"
	"github.com/optimm/Purrmit/internal/ledger"
	"github.com/optimm/Purrmit/internal/plan"
)

const (
	OpPreview       = "preview"
	OpApprove       = "approve"
	OpReject        = "reject"
	OpRun           = "run"
	OpRead          = "read"
	OpRevoke        = "revoke"
	OpReceipt       = "receipt"
	OpOverview      = "overview"
	OpCreateProfile = "create_profile"
	OpDeleteProfile = "delete_profile"
)

type Request struct {
	Op          string        `json:"op"`
	Repo        string        `json:"repo,omitempty"`
	PR          int           `json:"pr,omitempty"`
	Duration    time.Duration `json:"duration,omitempty"`
	Cap         int           `json:"cap,omitempty"`
	Checks      bool          `json:"checks,omitempty"`
	HumanOnly   bool          `json:"human_only,omitempty"`
	Version     int           `json:"version,omitempty"`
	Digest      string        `json:"digest,omitempty"`
	GrantID     string        `json:"grant_id,omitempty"`
	Profile     *Profile      `json:"profile,omitempty"`
	ProfileName string        `json:"profile_name,omitempty"`
}

type Response struct {
	Preview   *plan.Preview     `json:"preview,omitempty"`
	Receipt   *ledger.Receipt   `json:"receipt,omitempty"`
	Rejected  int               `json:"rejected,omitempty"`
	Run       *RunStatus        `json:"run,omitempty"`
	Read      *HumanRead        `json:"read,omitempty"`
	GitHubApp *github.AppConfig `json:"github_app,omitempty"`
	Overview  *Overview         `json:"overview,omitempty"`
}

// Overview is the current policy and a bounded window of human control records.
type Overview struct {
	Policy         plan.Policy
	Credential     string
	Profiles       []Profile
	Pending        []plan.Preview
	Grants         []GrantSummary
	RuntimeEnabled bool
	More           bool // Additional proposals, grants, or audit calls were omitted.
}

// Profile is a named preview template bound to this workspace's credential.
type Profile struct {
	Name       string
	HumanOnly  bool
	Checks     bool
	Minutes    int
	Cap        int
	Credential string
}

// GrantSummary describes a grant and its run state without upstream data.
type GrantSummary struct {
	Receipt   ledger.Receipt
	HumanOnly bool
	Run       *RunStatus
}

type HumanRead struct {
	PR     *broker.PR     `json:"pr"`
	Checks []broker.Check `json:"checks,omitempty"`
}

type RunStatus struct {
	State   string        `json:"state"`
	Roles   []string      `json:"roles"`
	Reason  string        `json:"reason,omitempty"`
	Preview *plan.Preview `json:"preview,omitempty"`
}
