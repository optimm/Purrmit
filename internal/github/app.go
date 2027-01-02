package github

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/optimm/Purrmit/internal/plan"
)

const (
	apiHost          = "api.github.com"
	apiVersion       = "2022-11-28"
	maxResponseBytes = 4 << 20
	upstreamTimeout  = 5 * time.Second
	maxVerifiedHeads = 100
)

var (
	errAppConfig   = errors.New("invalid GitHub App configuration")
	errAppRequest  = errors.New("invalid GitHub App request")
	errAppKey      = errors.New("GitHub App signing key unavailable")
	errAppToken    = errors.New("GitHub App installation token unavailable")
	errAppUpstream = errors.New("GitHub App upstream request failed")
	errAppMetadata = errors.New("invalid GitHub App response")
	repositoryName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*/[A-Za-z0-9_.-]+$`)
)

type AppConfig struct {
	AppID          int64
	InstallationID int64
	RepositoryID   int64
}

type appAdapter struct {
	ctx      context.Context
	cfg      AppConfig
	resource plan.Resource
	checks   bool
	client   *http.Client
	loadKey  func(int64) ([]byte, error)
	now      func() time.Time

	mu            sync.Mutex
	authAttempted bool
	token         string
	tokenExpiry   time.Time
	verifiedHeads map[string]struct{}
	pagination    checkPagination
}

// NewApp creates an adapter scoped to a single run. Keychain and network access
// begin only when the broker dispatches the first valid request.
func NewApp(ctx context.Context, cfg AppConfig, resource plan.Resource, checks bool) (Adapter, error) {
	_, repo, _ := strings.Cut(resource.Repo, "/")
	if ctx == nil || cfg.AppID <= 0 || cfg.InstallationID <= 0 || cfg.RepositoryID <= 0 ||
		resource.PR <= 0 || repo == "." || repo == ".." || !repositoryName.MatchString(resource.Repo) {
		return nil, errAppConfig
	}

	// HTTP/1.1 on fresh connections prevents net/http from replaying a data
	// request on a reused connection. Retries are metered by the broker.
	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	transport := &http.Transport{
		DialContext:            (&net.Dialer{Timeout: upstreamTimeout}).DialContext,
		TLSHandshakeTimeout:    upstreamTimeout,
		ResponseHeaderTimeout:  upstreamTimeout,
		MaxResponseHeaderBytes: 64 << 10,
		DisableKeepAlives:      true,
		DisableCompression:     true,
		Protocols:              protocols,
	}
	return &appAdapter{
		ctx:           ctx,
		cfg:           cfg,
		resource:      resource,
		checks:        checks,
		client:        appHTTPClient(transport),
		loadKey:       loadKeychainPEM,
		now:           time.Now,
		verifiedHeads: make(map[string]struct{}),
	}, nil
}

func appHTTPClient(transport http.RoundTripper) *http.Client {
	return &http.Client{
		Transport: transport,
		Timeout:   upstreamTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func (a *appAdapter) Do(req Request) (Response, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if !a.validRequest(req) {
		return Response{}, errAppRequest
	}
	if a.ctx.Err() != nil {
		return Response{}, errAppUpstream
	}
	if err := a.authenticate(); err != nil {
		return Response{}, err
	}
	if req.Action == plan.PRRead {
		return a.readPR()
	}
	return a.readChecks(req.Head, req.Page)
}

func (a *appAdapter) validRequest(req Request) bool {
	if req.Resource != a.resource {
		return false
	}
	switch req.Action {
	case plan.PRRead:
		return req.Page == 1 && req.Head == ""
	case plan.ChecksList:
		_, verified := a.verifiedHeads[req.Head]
		return a.checks && verified && req.Page >= 1 && req.Page <= maxCheckPages &&
			(req.Page == 1 || (a.pagination.head == req.Head && a.pagination.next == req.Page))
	default:
		return false
	}
}

type repository struct {
	ID       int64  `json:"id"`
	FullName string `json:"full_name"`
}

func (a *appAdapter) matches(repo repository) bool {
	return repo.ID == a.cfg.RepositoryID && repo.FullName == a.resource.Repo
}

func (a *appAdapter) readPR() (Response, error) {
	path := "/repos/" + a.resource.Repo + "/pulls/" + strconv.Itoa(a.resource.PR)
	body, headers, retryable, err := a.exchange(http.MethodGet, path, "", a.token, nil, http.StatusOK)
	if err != nil {
		return Response{Retryable: retryable}, err
	}

	var pr struct {
		Number int    `json:"number"`
		Title  string `json:"title"`
		Draft  *bool  `json:"draft"`
		Base   struct {
			Repo repository `json:"repo"`
		} `json:"base"`
		Head struct {
			SHA string `json:"sha"`
		} `json:"head"`
	}
	if len(headers.Values("Link")) != 0 || json.Unmarshal(body, &pr) != nil || pr.Number != a.resource.PR ||
		!a.matches(pr.Base.Repo) || !validSHA(pr.Head.SHA) || pr.Draft == nil || strings.TrimSpace(pr.Title) == "" {
		return Response{}, errAppMetadata
	}
	if _, known := a.verifiedHeads[pr.Head.SHA]; !known && len(a.verifiedHeads) >= maxVerifiedHeads {
		return Response{}, errAppMetadata
	}
	a.verifiedHeads[pr.Head.SHA] = struct{}{}
	return Response{Title: pr.Title, Draft: *pr.Draft, Head: pr.Head.SHA}, nil
}

func validSHA(sha string) bool {
	if len(sha) != 40 {
		return false
	}
	_, err := hex.DecodeString(sha)
	return err == nil
}

// exchange sends one request. Its errors contain no URL, header, body or
// transport details, and callers decide which failures can be retried.
func (a *appAdapter) exchange(method, path, query, bearer string, data io.Reader, expected int) ([]byte, http.Header, bool, error) {
	if a.ctx.Err() != nil {
		return nil, nil, false, errAppUpstream
	}
	target := url.URL{Scheme: "https", Host: apiHost, Path: path, RawQuery: query}
	req, err := http.NewRequestWithContext(a.ctx, method, target.String(), data)
	if err != nil {
		return nil, nil, false, errAppUpstream
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Authorization", "Bearer "+bearer)
	req.Header.Set("X-GitHub-Api-Version", apiVersion)
	req.Header.Set("User-Agent", "agent-security")
	if data != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	res, err := a.client.Do(req)
	if err != nil {
		return nil, nil, false, errAppUpstream
	}
	defer res.Body.Close()
	if res.StatusCode != expected {
		return nil, nil, len(res.Header.Values("Retry-After")) == 0 && retryableStatus(res.StatusCode), errAppUpstream
	}
	if res.ContentLength > maxResponseBytes {
		return nil, nil, false, errAppMetadata
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxResponseBytes+1))
	if err != nil || a.ctx.Err() != nil {
		return nil, nil, false, errAppUpstream
	}
	if len(body) > maxResponseBytes {
		return nil, nil, false, errAppMetadata
	}
	return body, res.Header, false, nil
}

func retryableStatus(code int) bool {
	switch code {
	case http.StatusInternalServerError, http.StatusBadGateway,
		http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}
