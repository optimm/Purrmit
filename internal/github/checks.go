package github

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

const (
	checkPageSize = 100
	maxCheckPages = 10
)

type checkPagination struct {
	head  string
	total int
	next  int
	seen  map[int64]struct{}
}

func (a *appAdapter) readChecks(head string, page int) (Response, error) {
	suffix := "/commits/" + head + "/check-runs"
	path := "/repos/" + a.resource.Repo + suffix
	numericPath := "/repositories/" + strconv.FormatInt(a.cfg.RepositoryID, 10) + suffix
	query := url.Values{
		"filter":   {"all"},
		"page":     {strconv.Itoa(page)},
		"per_page": {strconv.Itoa(checkPageSize)},
	}
	body, headers, retryable, err := a.exchange(http.MethodGet, path, query.Encode(), a.token, nil, http.StatusOK)
	if err != nil {
		return Response{Retryable: retryable}, err
	}

	var batch struct {
		Total int `json:"total_count"`
		Runs  []struct {
			ID     int64  `json:"id"`
			Head   string `json:"head_sha"`
			Name   string `json:"name"`
			Status string `json:"status"`
		} `json:"check_runs"`
	}
	offset := (page - 1) * checkPageSize
	if json.Unmarshal(body, &batch) != nil || batch.Total <= offset || batch.Total > maxCheckPages*checkPageSize ||
		len(batch.Runs) != min(checkPageSize, batch.Total-offset) {
		return Response{}, errAppMetadata
	}

	progress := a.pagination
	if page == 1 {
		progress = checkPagination{head: head, total: batch.Total, seen: make(map[int64]struct{}, batch.Total)}
	}
	lastPage := (batch.Total + checkPageSize - 1) / checkPageSize
	if progress.total != batch.Total || len(progress.seen) != offset ||
		!validCheckLinks(headers.Values("Link"), path, numericPath, page, lastPage) {
		return Response{}, errAppMetadata
	}

	checks := make([]Check, 0, len(batch.Runs))
	ids := make(map[int64]struct{}, len(batch.Runs))
	for _, run := range batch.Runs {
		_, previous := progress.seen[run.ID]
		_, duplicate := ids[run.ID]
		if run.ID <= 0 || previous || duplicate || run.Head != head || strings.TrimSpace(run.Name) == "" ||
			!validCheckStatus(run.Status) {
			return Response{}, errAppMetadata
		}
		ids[run.ID] = struct{}{}
		checks = append(checks, Check{Name: run.Name, Status: run.Status})
	}

	more := page < lastPage
	if more {
		for id := range ids {
			progress.seen[id] = struct{}{}
		}
		progress.next = page + 1
		a.pagination = progress
	} else {
		a.pagination = checkPagination{}
	}
	return Response{Head: head, Checks: checks, More: more}, nil
}

func validCheckStatus(status string) bool {
	switch status {
	case "queued", "in_progress", "completed", "waiting", "requested", "pending":
		return true
	default:
		return false
	}
}

// Link headers are assertions about an expected page. The adapter always
// constructs the next outbound URL from its own configuration and the pin.
func validCheckLinks(headers []string, path, numericPath string, page, lastPage int) bool {
	expected := map[string]int{"first": 1, "last": lastPage}
	if page < lastPage {
		expected["next"] = page + 1
	}
	if page > 1 {
		expected["prev"] = page - 1
	}
	seen := make(map[string]bool, len(expected))
	for _, header := range headers {
		for _, entry := range strings.Split(header, ",") {
			target, param, ok := strings.Cut(strings.TrimSpace(entry), ">")
			if !ok || !strings.HasPrefix(target, "<") || !strings.HasPrefix(param, ";") {
				return false
			}
			param = strings.TrimSpace(strings.TrimPrefix(param, ";"))
			relation, ok := strings.CutPrefix(param, `rel="`)
			if !ok || !strings.HasSuffix(relation, `"`) {
				return false
			}
			relation = strings.TrimSuffix(relation, `"`)
			targetPage, allowed := expected[relation]
			if !allowed || seen[relation] || !validCheckLink(target[1:], path, numericPath, targetPage) {
				return false
			}
			seen[relation] = true
		}
	}
	return seen["next"] == (page < lastPage)
}

func validCheckLink(raw, path, numericPath string, page int) bool {
	if strings.ContainsAny(raw, "%#") {
		return false
	}
	link, err := url.Parse(raw)
	if err != nil || link.Scheme != "https" || link.Host != apiHost || link.User != nil ||
		(link.Path != path && link.Path != numericPath) {
		return false
	}
	query, err := url.ParseQuery(link.RawQuery)
	if err != nil || len(query) != 3 {
		return false
	}
	expected := map[string]string{"filter": "all", "page": strconv.Itoa(page), "per_page": strconv.Itoa(checkPageSize)}
	for key, value := range expected {
		if len(query[key]) != 1 || query[key][0] != value {
			return false
		}
	}
	return true
}
