// Package control implements the authenticated human control service.
package control

import (
	"time"

	"agent-security/internal/github"
	"agent-security/internal/ledger"
	"agent-security/internal/plan"
)

const (
	OpPreview = "preview"
	OpApprove = "approve"
	OpReject  = "reject"
	OpRun     = "run"
	OpRevoke  = "revoke"
	OpReceipt = "receipt"
)

type Request struct {
	Op       string        `json:"op"`
	Repo     string        `json:"repo,omitempty"`
	PR       int           `json:"pr,omitempty"`
	Duration time.Duration `json:"duration,omitempty"`
	Cap      int           `json:"cap,omitempty"`
	Checks   bool          `json:"checks,omitempty"`
	Version  int           `json:"version,omitempty"`
	Digest   string        `json:"digest,omitempty"`
	GrantID  string        `json:"grant_id,omitempty"`
}

type Response struct {
	Preview   *plan.Preview     `json:"preview,omitempty"`
	Receipt   *ledger.Receipt   `json:"receipt,omitempty"`
	Rejected  int               `json:"rejected,omitempty"`
	Run       *RunStatus        `json:"run,omitempty"`
	GitHubApp *github.AppConfig `json:"github_app,omitempty"`
}

type RunStatus struct {
	State   string        `json:"state"`
	Roles   []string      `json:"roles"`
	Reason  string        `json:"reason,omitempty"`
	Preview *plan.Preview `json:"preview,omitempty"`
}
