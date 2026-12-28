package plan

import "time"

const (
	PRRead      = "github.pr.read"
	ChecksList  = "github.checks.list"
	Coordinator = "coordinator"
	PRReader    = "pr-reader"
	CheckReader = "check-reader"
)

type Resource struct {
	Repo string
	PR   int
}

type Role struct {
	ID       string
	Parent   string
	Perform  []string
	Delegate []string
}

type Action struct {
	Name    string
	Version string
	Fields  []string
}

type Plan struct {
	Schema      string
	Service     string
	Creator     string
	Resource    Resource
	Roles       []Role
	Actions     []Action
	Duration    time.Duration
	Deadline    time.Time
	Cap         int
	ProfileName string `json:",omitempty"`
}

type Policy struct {
	Human         string
	Resource      Resource
	HumanPerform  []string
	HumanDelegate []string
	Roles         []Role
	Actions       []Action
	MaxDuration   time.Duration
	MaxCap        int
}
