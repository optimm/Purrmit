package demo

import (
	"fmt"
	"time"

	"github.com/optimm/Purrmit/internal/github"
	"github.com/optimm/Purrmit/internal/plan"
)

const pinnedHead = "7c92a3e0123456789abcdef0123456789abcdef0"

func policy() plan.Policy {
	return plan.Policy{
		Human:         "Sam",
		Resource:      plan.Resource{Repo: "acme/widget", PR: 42},
		HumanPerform:  []string{plan.PRRead, plan.ChecksList},
		HumanDelegate: []string{plan.PRRead, plan.ChecksList},
		Roles: []plan.Role{
			{ID: plan.Coordinator, Perform: []string{}, Delegate: []string{plan.PRRead, plan.ChecksList}},
			{ID: plan.PRReader, Parent: plan.Coordinator, Perform: []string{plan.PRRead}},
			{ID: plan.CheckReader, Parent: plan.Coordinator, Perform: []string{plan.ChecksList}},
		},
		Actions: []plan.Action{
			{Name: plan.PRRead, Version: "v1", Fields: []string{"title", "draft", "head"}},
			{Name: plan.ChecksList, Version: "v1", Fields: []string{"name", "status"}},
		},
		MaxDuration: 10 * time.Minute,
		MaxCap:      6,
	}
}

func previous() plan.Plan {
	started := start()
	return plan.Plan{
		Schema: "v1", Service: "github", Creator: "Sam",
		Resource: plan.Resource{Repo: "acme/widget", PR: 42},
		Roles: []plan.Role{
			{ID: plan.Coordinator, Delegate: []string{plan.PRRead}},
			{ID: plan.PRReader, Parent: plan.Coordinator, Perform: []string{plan.PRRead}},
		},
		Actions:  []plan.Action{{Name: plan.PRRead, Version: "v1", Fields: []string{"title", "draft", "head"}}},
		Duration: 5 * time.Minute, Deadline: started.Add(-5 * time.Minute), Cap: 4,
	}
}

func proposed() plan.Plan {
	started := start()
	return plan.Plan{
		Schema: "v1", Service: "github", Creator: "Sam",
		Resource: plan.Resource{Repo: "acme/widget", PR: 42},
		Roles: []plan.Role{
			{ID: plan.Coordinator, Delegate: []string{plan.PRRead, plan.ChecksList}},
			{ID: plan.PRReader, Parent: plan.Coordinator, Perform: []string{plan.PRRead}},
			{ID: plan.CheckReader, Parent: plan.Coordinator, Perform: []string{plan.ChecksList}},
		},
		Actions: []plan.Action{
			{Name: plan.PRRead, Version: "v1", Fields: []string{"title", "draft", "head"}},
			{Name: plan.ChecksList, Version: "v1", Fields: []string{"name", "status"}},
		},
		Duration: 10 * time.Minute, Deadline: started.Add(10 * time.Minute), Cap: 6,
	}
}

func start() time.Time { return time.Date(2026, time.December, 18, 15, 0, 0, 0, time.UTC) }

// fakeGitHub records every attempted upstream request and serves only the demo PR.
type fakeGitHub struct{ Requests []github.Request }

func (f *fakeGitHub) Do(req github.Request) (github.Response, error) {
	f.Requests = append(f.Requests, req)
	resource := plan.Resource{Repo: "acme/widget", PR: 42}
	if req.Resource != resource {
		return github.Response{}, fmt.Errorf("unexpected resource: %+v", req.Resource)
	}
	switch req.Action {
	case plan.PRRead:
		if req.Head != "" || req.Page != 1 {
			return github.Response{}, fmt.Errorf("unexpected PR read request: %+v", req)
		}
		return github.Response{Title: "Improve widget handling", Draft: false, Head: pinnedHead}, nil
	case plan.ChecksList:
		if req.Head != pinnedHead {
			return github.Response{}, fmt.Errorf("checks must use pinned head %q", pinnedHead)
		}
		switch req.Page {
		case 1:
			return github.Response{Checks: []github.Check{{Name: "build", Status: "completed"}}, More: true}, nil
		case 2:
			return github.Response{Checks: []github.Check{{Name: "integration", Status: "pending"}}}, nil
		default:
			return github.Response{}, fmt.Errorf("unexpected checks page %d", req.Page)
		}
	default:
		return github.Response{}, fmt.Errorf("unexpected action %q", req.Action)
	}
}
