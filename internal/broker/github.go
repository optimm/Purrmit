package broker

import (
	"encoding/hex"
	"slices"
	"strings"

	"github.com/optimm/Purrmit/internal/github"
	"github.com/optimm/Purrmit/internal/plan"
)

const maxCheckPages = 10

func (b *Broker) readPR(d *dispatch) (Result, string) {
	response, failure := b.request(d, 1)
	if failure.Decision != "" {
		return failure, ""
	}
	if !validHead(response.Head) || response.More {
		return outcome(Unknown, "invalid_metadata"), ""
	}
	pr := &PR{}
	for _, field := range d.fields {
		switch field {
		case "title":
			if strings.TrimSpace(response.Title) == "" {
				return outcome(Unknown, "invalid_metadata"), ""
			}
			pr.Title = copyPtr(&response.Title)
		case "draft":
			pr.Draft = copyPtr(&response.Draft)
		case "head":
			pr.Head = copyPtr(&response.Head)
		}
	}
	result := outcome(OK, "allowed")
	result.PR = pr
	return result, response.Head
}

func validHead(head string) bool {
	if len(head) != 40 {
		return false
	}
	_, err := hex.DecodeString(head)
	return err == nil
}

func (b *Broker) listChecks(d *dispatch) Result {
	if d.pin == "" {
		return outcome(Unknown, "head_not_pinned")
	}
	name, status := slices.Contains(d.fields, "name"), slices.Contains(d.fields, "status")
	var projected []Check
	for page := 1; page <= maxCheckPages; page++ {
		response, failure := b.request(d, page)
		if failure.Decision != "" {
			return failure
		}
		if len(response.Checks) == 0 || (response.Head != "" && response.Head != d.pin) {
			return outcome(Unknown, "incomplete_checks")
		}
		for _, check := range response.Checks {
			if strings.TrimSpace(check.Name) == "" || strings.TrimSpace(check.Status) == "" {
				return outcome(Unknown, "incomplete_checks")
			}
			selected := Check{}
			if name {
				selected.Name = copyPtr(&check.Name)
			}
			if status {
				selected.Status = copyPtr(&check.Status)
			}
			projected = append(projected, selected)
		}
		if !response.More {
			result := outcome(OK, "allowed")
			result.Checks = projected
			return result
		}
	}
	return outcome(Unknown, "pagination_limit")
}

func (b *Broker) request(d *dispatch, page int) (github.Response, Result) {
	req := github.Request{Action: d.input.Action, Resource: d.input.Resource, Page: page}
	// A metadata refresh may inspect the PR's current head. Checks use the pin.
	if d.input.Action == plan.ChecksList {
		req.Head = d.pin
	}
	for try := 0; try < 2; try++ {
		index, failure := b.reserve(d, page)
		if failure.Decision != "" {
			return github.Response{}, failure
		}
		response, err := b.adapter.Do(req)
		attempt := "response"
		switch {
		case response.Retryable:
			attempt = "retryable_error"
		case err != nil:
			attempt = "upstream_error"
		}
		if err := b.recordAttempt(d, index, attempt); err != nil {
			return github.Response{}, outcome(Unknown, ledgerUnavailable)
		}
		switch attempt {
		case "upstream_error":
			return github.Response{}, outcome(Unknown, attempt)
		case "response":
			return response, Result{}
		}
	}
	return github.Response{}, outcome(Unknown, "upstream_error")
}
