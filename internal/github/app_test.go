package github

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/optimm/Purrmit/internal/plan"
)

const (
	pinnedSHA = "0123456789abcdef0123456789abcdef01234567"
	movedSHA  = "1123456789abcdef0123456789abcdef01234567"
	canary    = "private_canary_credential"
	prJSON    = `{"number":42,"title":"review","draft":false,"head":{"sha":"` + pinnedSHA +
		`"},"base":{"repo":{"id":3,"full_name":"owner/repo"}},"body":"` + canary + `"}`
)

var (
	testConfig   = AppConfig{AppID: 1, InstallationID: 2, RepositoryID: 3}
	testResource = plan.Resource{Repo: "owner/repo", PR: 42}
	testNow      = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	prRequest    = Request{Action: plan.PRRead, Resource: testResource, Page: 1}
)

type appTransport func(*http.Request) (*http.Response, error)

func (f appTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func appReply(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

func tokenJSON(checks bool) string {
	permission := ""
	if checks {
		permission = `,"checks":"read"`
	}
	return `{"token":"` + canary + `","expires_at":"2026-01-01T13:00:00Z",` +
		`"permissions":{"pull_requests":"read","metadata":"read"` + permission + `},` +
		`"repositories":[{"id":3,"full_name":"owner/repo"}]}`
}

func fakeApp(t *testing.T, ctx context.Context, checks bool, key []byte, transport appTransport) (*appAdapter, *int) {
	t.Helper()
	adapter, err := NewApp(ctx, testConfig, testResource, checks)
	if err != nil {
		t.Fatal(err)
	}
	app := adapter.(*appAdapter)
	app.client = appHTTPClient(transport)
	app.now = func() time.Time { return testNow }
	loads := new(int)
	app.loadKey = func(id int64) ([]byte, error) {
		*loads = *loads + 1
		if id != testConfig.AppID {
			t.Fatalf("Keychain account: %d", id)
		}
		return append([]byte(nil), key...), nil
	}
	return app, loads
}

func TestAppAdapter(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})

	t.Run("restricted exchange and pinned pagination", func(t *testing.T) {
		var calls []string
		transport := func(req *http.Request) (*http.Response, error) {
			if req.URL.Scheme != "https" || req.URL.Host != apiHost || req.URL.User != nil ||
				req.Header.Get("X-GitHub-Api-Version") != apiVersion {
				t.Fatal("unexpected origin or API version")
			}
			calls = append(calls, req.Method+" "+req.URL.RequestURI())
			switch len(calls) {
			case 1:
				if got := calls[0]; got != "POST /app/installations/2/access_tokens" {
					t.Fatalf("unexpected token request %q", got)
				}
				verifyJWT(t, req.Header.Get("Authorization"), &key.PublicKey)
				body, err := io.ReadAll(req.Body)
				if err != nil || string(body) != `{"repository_ids":[3],"permissions":{"checks":"read","pull_requests":"read"}}` {
					t.Fatal("token request was not scoped")
				}
				return appReply(http.StatusCreated, tokenJSON(true)), nil
			case 2, 3:
				if calls[len(calls)-1] != "GET /repos/owner/repo/pulls/42" || req.Header.Get("Authorization") != "Bearer "+canary {
					t.Fatal("unexpected PR request")
				}
				if len(calls) == 3 {
					return appReply(http.StatusOK, strings.Replace(prJSON, pinnedSHA, movedSHA, 1)), nil
				}
				return appReply(http.StatusOK, prJSON), nil
			case 4, 5:
				page := len(calls) - 3
				want := fmt.Sprintf("GET /repos/owner/repo/commits/%s/check-runs?filter=all&page=%d&per_page=100", pinnedSHA, page)
				if calls[len(calls)-1] != want || req.Header.Get("Authorization") != "Bearer "+canary {
					t.Fatal("unexpected checks request")
				}
				if page == 1 {
					res := appReply(http.StatusOK, checkJSON(pinnedSHA, 101, 1, 100))
					res.Header.Set("Link", `<https://api.github.com/repositories/3/commits/`+pinnedSHA+
						`/check-runs?filter=all&per_page=100&page=2>; rel="next"`)
					return res, nil
				}
				return appReply(http.StatusOK, checkJSON(pinnedSHA, 101, 101, 1)), nil
			default:
				t.Fatal("unexpected extra transport call")
				return nil, nil
			}
		}

		a, loads := fakeApp(t, context.Background(), true, keyPEM, transport)
		checks := Request{Action: plan.ChecksList, Resource: testResource, Head: pinnedSHA, Page: 1}
		assertAppFailure(t, a, checks, false)
		if *loads != 0 || len(calls) != 0 {
			t.Fatal("invalid request loaded credentials")
		}
		pr, err := a.Do(prRequest)
		if err != nil || pr.Head != pinnedSHA || pr.Title != "review" || pr.Draft || pr.More {
			t.Fatal("wrong PR projection")
		}
		if pr, err = a.Do(prRequest); err != nil || pr.Head != movedSHA {
			t.Fatal("wrong refreshed PR projection")
		}

		second := checks
		second.Page = 2
		assertAppFailure(t, a, second, false)
		first, err := a.Do(checks)
		if err != nil || !first.More || first.Head != pinnedSHA || len(first.Checks) != 100 {
			t.Fatal("wrong first check page")
		}
		last, err := a.Do(second)
		if err != nil || last.More || len(last.Checks) != 1 || last.Checks[0] != (Check{Name: "build", Status: "completed"}) {
			t.Fatal("wrong last check page")
		}
		assertAppFailure(t, a, second, false)
		if len(calls) != 5 || *loads != 1 {
			t.Fatal("unexpected credential reload or network request")
		}
	})

	t.Run("reject token scope and expiry mismatches", func(t *testing.T) {
		for _, tc := range []struct{ name, from, to string }{
			{"id", `"id":3`, `"id":4`},
			{"name", "owner/repo", "owner/other"},
			{"extra repository", `"id":3,"full_name":"owner/repo"}`, `"id":3,"full_name":"owner/repo"},{"id":4,"full_name":"owner/other"}`},
			{"write", `"pull_requests":"read"`, `"pull_requests":"write"`},
			{"checks", `"metadata":"read"`, `"metadata":"read","checks":"read"`},
			{"unknown permission", `"metadata":"read"`, `"metadata":"read","unknown":""`},
			{"expired", "13:00:00Z", "12:00:00Z"},
			{"too long", "13:00:00Z", "14:00:00Z"},
			{"bad token", canary, canary + `\n`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				calls := 0
				a, _ := fakeApp(t, context.Background(), false, keyPEM, func(req *http.Request) (*http.Response, error) {
					calls++
					if req.Method != http.MethodPost {
						t.Fatal("unvalidated credential reached a data endpoint")
					}
					body, err := io.ReadAll(req.Body)
					if err != nil || string(body) != `{"repository_ids":[3],"permissions":{"pull_requests":"read"}}` {
						t.Fatal("PR-only token request was not scoped")
					}
					return appReply(http.StatusCreated, strings.Replace(tokenJSON(false), tc.from, tc.to, 1)), nil
				})
				assertAppFailure(t, a, prRequest, false)
				assertAppFailure(t, a, prRequest, false)
				if calls != 1 {
					t.Fatal("invalid credential exchange was replayed")
				}
			})
		}
	})

	t.Run("reject unexpected data and never follow redirects", func(t *testing.T) {
		for _, tc := range []struct {
			name, body string
			status     int
			header     string
			retry      bool
		}{
			{"number", strings.Replace(prJSON, "42", "43", 1), 200, "", false},
			{"base", strings.Replace(prJSON, "owner/repo", "owner/other", 1), 200, "", false},
			{"sha", strings.Replace(prJSON, pinnedSHA, "branch", 1), 200, "", false},
			{"redirect", canary, 307, "Location", false},
			{"temporary", canary, 503, "", true},
			{"rate limited", canary, 429, "", false},
			{"retry later", canary, 503, "Retry-After", false},
			{"oversized", strings.Repeat(" ", maxResponseBytes+1), 200, "", false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				calls := 0
				a, _ := fakeApp(t, context.Background(), false, keyPEM, func(req *http.Request) (*http.Response, error) {
					calls++
					if calls == 1 {
						return appReply(http.StatusCreated, tokenJSON(false)), nil
					}
					if calls != 2 || req.URL.Host != apiHost {
						t.Fatal("redirect or transparent retry occurred")
					}
					res := appReply(tc.status, tc.body)
					if tc.header != "" {
						res.Header.Set(tc.header, "https://example.invalid/"+canary)
					}
					return res, nil
				})
				assertAppFailure(t, a, prRequest, tc.retry)
				if calls != 2 {
					t.Fatal("unexpected number of requests")
				}
			})
		}
	})

	t.Run("suppress key and transport errors", func(t *testing.T) {
		a, _ := fakeApp(t, context.Background(), false, []byte(canary), func(*http.Request) (*http.Response, error) {
			t.Fatal("malformed key reached transport")
			return nil, nil
		})
		assertAppFailure(t, a, prRequest, false)

		a, _ = fakeApp(t, context.Background(), false, keyPEM, func(req *http.Request) (*http.Response, error) {
			if req.Method == http.MethodPost {
				return appReply(http.StatusCreated, tokenJSON(false)), nil
			}
			return nil, errors.New(canary)
		})
		assertAppFailure(t, a, prRequest, false)
	})

	t.Run("cancel between authentication and data", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		a, _ := fakeApp(t, ctx, false, keyPEM, func(req *http.Request) (*http.Response, error) {
			if req.Method != http.MethodPost {
				t.Fatal("cancelled run reached a data endpoint")
			}
			cancel()
			return appReply(http.StatusCreated, tokenJSON(false)), nil
		})
		assertAppFailure(t, a, prRequest, false)
	})

	t.Run("reject partial and inconsistent check pages", func(t *testing.T) {
		for _, tc := range []struct{ name, body, link string }{
			{"empty", checkJSON(pinnedSHA, 0, 1, 0), ""},
			{"truncated", checkJSON(pinnedSHA, 2, 1, 1), ""},
			{"wrong pin", checkJSON(movedSHA, 1, 1, 1), ""},
			{"missing next", checkJSON(pinnedSHA, 101, 1, 100), ""},
			{"duplicate", strings.Replace(checkJSON(pinnedSHA, 2, 1, 2), `"id":2`, `"id":1`, 1), ""},
			{"unexpected next", checkJSON(pinnedSHA, 1, 1, 1), "https://api.github.com/repositories/3"},
			{"wrong next destination", checkJSON(pinnedSHA, 101, 1, 100), "https://example.invalid/" + canary},
		} {
			t.Run(tc.name, func(t *testing.T) {
				a, _ := fakeApp(t, context.Background(), true, keyPEM, func(req *http.Request) (*http.Response, error) {
					switch {
					case req.Method == http.MethodPost:
						return appReply(http.StatusCreated, tokenJSON(true)), nil
					case strings.HasSuffix(req.URL.Path, "/check-runs"):
						res := appReply(http.StatusOK, tc.body)
						if tc.link != "" {
							res.Header.Set("Link", "<"+tc.link+`>; rel="next"`)
						}
						return res, nil
					default:
						return appReply(http.StatusOK, prJSON), nil
					}
				})
				if _, err := a.Do(prRequest); err != nil {
					t.Fatal("PR seed failed", err)
				}
				assertAppFailure(t, a, Request{Action: plan.ChecksList, Resource: testResource, Head: pinnedSHA, Page: 1}, false)
			})
		}
	})
	t.Run("reject inconsistent later pages", func(t *testing.T) {
		for _, tc := range []struct {
			name  string
			total int
			id    int
		}{
			{"total changed", 102, 101},
			{"previously seen ID", 101, 100},
		} {
			t.Run(tc.name, func(t *testing.T) {
				a, _ := fakeApp(t, context.Background(), true, keyPEM, func(req *http.Request) (*http.Response, error) {
					if req.Method == http.MethodPost {
						return appReply(http.StatusCreated, tokenJSON(true)), nil
					}
					switch req.URL.Query().Get("page") {
					case "1":
						res := appReply(http.StatusOK, checkJSON(pinnedSHA, 101, 1, 100))
						res.Header.Set("Link", `<https://api.github.com/repos/owner/repo/commits/`+pinnedSHA+
							`/check-runs?filter=all&per_page=100&page=2>; rel="next"`)
						return res, nil
					case "2":
						return appReply(http.StatusOK, checkJSON(pinnedSHA, tc.total, tc.id, tc.total-100)), nil
					default:
						return appReply(http.StatusOK, prJSON), nil
					}
				})
				if _, err := a.Do(prRequest); err != nil {
					t.Fatal("PR seed failed", err)
				}
				req := Request{Action: plan.ChecksList, Resource: testResource, Head: pinnedSHA, Page: 1}
				if page, err := a.Do(req); err != nil || !page.More {
					t.Fatal("first page failed", err)
				}
				req.Page = 2
				assertAppFailure(t, a, req, false)
			})
		}
	})
}

func TestAppConfig(t *testing.T) {
	for _, resource := range []plan.Resource{
		{Repo: "other.example/owner/repo", PR: 42},
		{Repo: "owner/..", PR: 42},
		{Repo: "owner/repo?q=x", PR: 42},
		{Repo: "owner/repo", PR: -1},
	} {
		if _, err := NewApp(context.Background(), testConfig, resource, true); !errors.Is(err, errAppConfig) {
			t.Fatal("accepted unsafe resource")
		}
	}
	if _, err := NewApp(context.Background(), AppConfig{}, testResource, true); !errors.Is(err, errAppConfig) {
		t.Fatal("accepted missing configuration")
	}
}

func TestAppCheckLink(t *testing.T) {
	path := "/repos/owner/repo/commits/" + pinnedSHA + "/check-runs"
	numeric := "/repositories/3/commits/" + pinnedSHA + "/check-runs"
	query := "?filter=all&page=2&per_page=100"
	for _, target := range []string{
		"http://api.github.com" + path + query,
		"https://api.github.com:443" + path + query,
		"https://api.github.com@other.invalid" + path + query,
		"https://other@api.github.com" + path + query,
		"https://api.github.com" + strings.Replace(numeric, "/3/", "/4/", 1) + query,
		"https://api.github.com" + strings.Replace(path, pinnedSHA, movedSHA, 1) + query,
		"https://api.github.com" + strings.Replace(path, "owner", "%6fwner", 1) + query,
		"https://api.github.com" + path + query + "#",
		"https://api.github.com" + path + query + "&page=2",
		"https://api.github.com" + path + query + "&status=completed",
		"https://api.github.com" + path + strings.Replace(query, "page=2", "page=3", 1),
	} {
		if validCheckLinks([]string{"<" + target + `>; rel="next"`}, path, numeric, 1, 2) {
			t.Errorf("accepted invalid pagination link %q", target)
		}
	}
	good := "<https://api.github.com" + path + query + `>; rel="next"`
	if !validCheckLinks([]string{good}, path, numeric, 1, 2) || validCheckLinks([]string{good, good}, path, numeric, 1, 2) {
		t.Fatal("failed to distinguish one valid link from duplicate relations")
	}
}

func assertAppFailure(t *testing.T, a Adapter, req Request, retry bool) {
	t.Helper()
	res, err := a.Do(req)
	if err == nil || strings.Contains(err.Error(), canary) || res.Retryable != retry ||
		res.Title != "" || res.Head != "" || res.Draft || res.More || len(res.Checks) != 0 {
		t.Fatal("unexpected success, retry decision or unfiltered response")
	}
}

func verifyJWT(t *testing.T, authorization string, key *rsa.PublicKey) {
	t.Helper()
	jwt, ok := strings.CutPrefix(authorization, "Bearer ")
	parts := strings.Split(jwt, ".")
	if !ok || len(parts) != 3 {
		t.Fatal("missing JWT")
	}
	header, err1 := base64.RawURLEncoding.DecodeString(parts[0])
	claims, err2 := base64.RawURLEncoding.DecodeString(parts[1])
	sig, err3 := base64.RawURLEncoding.DecodeString(parts[2])
	var c struct {
		Issuer string `json:"iss"`
		Issued int64  `json:"iat"`
		Expiry int64  `json:"exp"`
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err1 != nil || err2 != nil || err3 != nil || string(header) != `{"alg":"RS256","typ":"JWT"}` ||
		json.Unmarshal(claims, &c) != nil || c.Issuer != "1" || c.Issued != testNow.Add(-time.Minute).Unix() ||
		c.Expiry != testNow.Add(5*time.Minute).Unix() || rsa.VerifyPKCS1v15(key, crypto.SHA256, digest[:], sig) != nil {
		t.Fatal("invalid RS256 JWT")
	}
}

func checkJSON(sha string, total, firstID, count int) string {
	var b strings.Builder
	fmt.Fprintf(&b, `{"total_count":%d,"check_runs":[`, total)
	for i := range count {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `{"id":%d,"head_sha":%q,"name":"build","status":"completed","output":%q}`, firstID+i, sha, canary)
	}
	b.WriteString("]}")
	return b.String()
}
