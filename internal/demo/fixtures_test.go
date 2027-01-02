package demo

import (
	"testing"
	"time"

	"github.com/optimm/Purrmit/internal/github"
	"github.com/optimm/Purrmit/internal/plan"
)

func TestFixturesDescribeRepeatRun(t *testing.T) {
	if got, want := start(), time.Date(2026, 12, 18, 15, 0, 0, 0, time.UTC); !got.Equal(want) {
		t.Fatalf("start() = %s, want %s", got, want)
	}
	old, next, p := previous(), proposed(), policy()
	if !old.Deadline.Equal(time.Date(2026, 12, 18, 14, 55, 0, 0, time.UTC)) || old.Cap != 4 || len(old.Roles) != 2 {
		t.Fatalf("unexpected previous plan: %+v", old)
	}
	if !next.Deadline.Equal(time.Date(2026, 12, 18, 15, 10, 0, 0, time.UTC)) || next.Cap != 6 || len(next.Roles) != 3 {
		t.Fatalf("unexpected proposed plan: %+v", next)
	}
	if p.Human != "Sam" || p.Resource != (plan.Resource{Repo: "acme/widget", PR: 42}) {
		t.Fatalf("unexpected policy identity/resource: %+v", p)
	}
	if got := next.Roles[1].Perform; len(got) != 1 || got[0] != plan.PRRead {
		t.Fatalf("PR reader scope = %v", got)
	}
	if got := next.Roles[2].Perform; len(got) != 1 || got[0] != plan.ChecksList {
		t.Fatalf("check reader scope = %v", got)
	}
}

func TestFakeGitHubPinsAndPaginatesChecks(t *testing.T) {
	f := &fakeGitHub{}
	resource := plan.Resource{Repo: "acme/widget", PR: 42}
	pr, err := f.Do(github.Request{Action: plan.PRRead, Resource: resource, Page: 1})
	if err != nil {
		t.Fatal(err)
	}
	if pr.Head != pinnedHead || len(pr.Head) != 40 || pr.Title == "" {
		t.Fatalf("unexpected PR response: %+v", pr)
	}
	first, err := f.Do(github.Request{Action: plan.ChecksList, Resource: resource, Head: pinnedHead, Page: 1})
	if err != nil {
		t.Fatal(err)
	}
	second, err := f.Do(github.Request{Action: plan.ChecksList, Resource: resource, Head: pinnedHead, Page: 2})
	if err != nil {
		t.Fatal(err)
	}
	if !first.More || len(first.Checks) != 1 || first.Checks[0].Status != "completed" || len(second.Checks) != 1 || second.Checks[0].Status != "pending" {
		t.Fatalf("unexpected check pages: %+v / %+v", first, second)
	}
	if len(f.Requests) != 3 {
		t.Fatalf("recorded %d requests, want 3", len(f.Requests))
	}
}

func TestFakeGitHubRejectsWrongHeadAndResource(t *testing.T) {
	f := &fakeGitHub{}
	_, err := f.Do(github.Request{Action: plan.ChecksList, Resource: plan.Resource{Repo: "acme/widget", PR: 42}, Head: "wrong", Page: 1})
	if err == nil {
		t.Fatal("checks accepted an unpinned head")
	}
	_, err = f.Do(github.Request{Action: plan.PRRead, Resource: plan.Resource{Repo: "other/repo", PR: 42}, Page: 1})
	if err == nil {
		t.Fatal("adapter accepted a different repository")
	}
	if len(f.Requests) != 2 {
		t.Fatalf("recorded %d attempted requests, want 2", len(f.Requests))
	}
}
