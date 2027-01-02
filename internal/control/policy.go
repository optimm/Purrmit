package control

import (
	"slices"
	"time"

	"github.com/optimm/Purrmit/internal/plan"
)

const (
	maxDuration = 10 * time.Minute
	maxCap      = 6
)

func readPolicy(human string, resource plan.Resource) plan.Policy {
	return plan.Policy{
		Human:         human,
		Resource:      resource,
		HumanPerform:  []string{plan.PRRead, plan.ChecksList},
		HumanDelegate: []string{plan.PRRead, plan.ChecksList},
		Roles: []plan.Role{
			{ID: plan.Coordinator, Delegate: []string{plan.PRRead, plan.ChecksList}},
			{ID: plan.PRReader, Parent: plan.Coordinator, Perform: []string{plan.PRRead}},
			{ID: plan.CheckReader, Parent: plan.Coordinator, Perform: []string{plan.ChecksList}},
		},
		Actions: []plan.Action{
			{Name: plan.PRRead, Version: "v1", Fields: []string{"title", "draft", "head"}},
			{Name: plan.ChecksList, Version: "v1", Fields: []string{"name", "status"}},
		},
		MaxDuration: maxDuration,
		MaxCap:      maxCap,
	}
}

func requestedPlan(policy plan.Policy, duration time.Duration, cap int, checks, humanOnly bool, now time.Time) plan.Plan {
	p := plan.Plan{
		Schema: "v1", Service: "github", Creator: policy.Human, Resource: policy.Resource,
		Duration: duration, Deadline: now.UTC().Add(duration), Cap: cap,
	}
	// Policy actions are ordered with the optional checks read last.
	p.Actions = policy.Actions[:1]
	if checks {
		p.Actions = policy.Actions
	}
	if humanOnly {
		role := plan.Role{ID: p.Creator}
		for _, action := range p.Actions {
			role.Perform = append(role.Perform, action.Name)
		}
		p.Roles = []plan.Role{role}
	} else if checks {
		p.Roles = policy.Roles
	} else {
		p.Roles = slices.Clone(policy.Roles[:2])
		p.Roles[0].Delegate = []string{plan.PRRead}
	}
	return p
}
