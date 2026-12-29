package vault

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"reflect"
	"strings"
	"testing"
)

const (
	testAPIEndpoint = "https://api.example.com/v1/health"
	testAPIToken    = "offline-fake-token"
)

func TestValidAPIEndpointAndField(t *testing.T) {
	for _, endpoint := range []string{
		testAPIEndpoint, "https://api.example.com/", "https://x1.example.org/V1/a-b_~.c/",
		"https://api.example.com/" + strings.Repeat("a", 176),
	} {
		if !ValidEndpoint(http.MethodGet, endpoint) || !ValidEndpoint(http.MethodHead, endpoint) {
			t.Errorf("valid endpoint rejected: %q", endpoint)
		}
	}
	for _, endpoint := range []string{
		"", "http://api.example.com/v1", "HTTPS://api.example.com/v1", "https://API.example.com/v1",
		"https://api.example.com", "https://api.example.com./v1", "https://api.example.com:443/v1",
		"https://api.example.com:8443/v1", "https://user@api.example.com/v1",
		"https://127.0.0.1/v1", "https://8.8.8.8/v1", "https://[2001:4860::1]/v1",
		"https://127.0.0.0x1/v1", "https://localhost/v1", "https://foo.localhost/v1",
		"https://metadata.google.internal/v1", "https://router.home.arpa/v1",
		"https://a-.example.com/", "https://api.example.com/v1?x=1", "https://api.example.com/v1#",
		"https://api.example.com/v1%2fa", "https://api.example.com/a/../v1", "https://api.example.com/a/./v1",
		"https://api.example.com//", "https://api.example.com/x//", "https://api.example.com/a//v1",
		"https://api.example.com/v1\\x", "https://api.example.com/é",
		"https://api.example.com/" + strings.Repeat("a", 177),
	} {
		if ValidEndpoint(http.MethodGet, endpoint) {
			t.Errorf("invalid endpoint accepted: %q", endpoint)
		}
	}
	for _, method := range []string{"", "get", http.MethodPost, http.MethodOptions} {
		if ValidEndpoint(method, testAPIEndpoint) {
			t.Errorf("invalid method accepted: %q", method)
		}
	}

	for _, field := range []string{"state", "_internal", "Ready_42", strings.Repeat("a", 64)} {
		if !ValidField(field) {
			t.Errorf("valid field rejected: %q", field)
		}
	}
	for _, field := range []string{"", "a.b", "1field", "a-b", "field\n", "é", strings.Repeat("a", 65)} {
		if ValidField(field) {
			t.Errorf("invalid field accepted: %q", field)
		}
	}
}

func TestAPIEntryBinding(t *testing.T) {
	store := Store{}
	for _, token := range []string{
		"", "1234567", strings.Repeat("a", MaxAPITokenBytes+1),
		"some token", "some=token", "some\r\ntoken", "é----token", "========",
	} {
		if err := store.AddAPI("binding", http.MethodGet, testAPIEndpoint, []byte(token)); err != ErrInvalidSecret {
			t.Errorf("invalid token was accepted: %v", err)
		}
	}
	for _, token := range []string{"12345678", "abcd+/~_=", strings.Repeat("a", MaxAPITokenBytes)} {
		if !validAPIToken([]byte(token)) {
			t.Error("bearer-safe token was rejected")
		}
	}

	for _, tc := range []struct {
		name, method, endpoint, field string
		entryKind                     entryKind
		envelope                      []byte
		wantErr                       error
	}{
		{"bound", http.MethodGet, testAPIEndpoint, "state", apiEntry, encodeAPIEnvelope(http.MethodGet, testAPIEndpoint, []byte(testAPIToken)), nil},
		{"ordinary entry", http.MethodGet, testAPIEndpoint, "", secretEntry, encodeAPIEnvelope(http.MethodGet, testAPIEndpoint, []byte(testAPIToken)), ErrNotFound},
		{"raw token", http.MethodGet, testAPIEndpoint, "", apiEntry, []byte(testAPIToken), ErrUnavailable},
		{"method mismatch", http.MethodHead, testAPIEndpoint, "", apiEntry, encodeAPIEnvelope(http.MethodGet, testAPIEndpoint, []byte(testAPIToken)), ErrUnavailable},
		{"endpoint mismatch", http.MethodGet, testAPIEndpoint + "/", "", apiEntry, encodeAPIEnvelope(http.MethodGet, testAPIEndpoint, []byte(testAPIToken)), ErrUnavailable},
		{"HEAD field", http.MethodHead, testAPIEndpoint, "state", apiEntry, nil, ErrInvalidField},
		{"nested field", http.MethodGet, testAPIEndpoint, "object.state", apiEntry, nil, ErrInvalidField},
	} {
		t.Run(tc.name, func(t *testing.T) {
			searches := 0
			read := func(name string, kind entryKind) ([]byte, error) {
				searches++
				if name != "binding" || kind != apiEntry {
					t.Fatal("reader did not search the bound entry namespace")
				}
				if kind != tc.entryKind {
					return nil, ErrNotFound
				}
				return tc.envelope, nil
			}
			r, err := openAPIReader("binding", tc.method, tc.endpoint, tc.field, read)
			if err != tc.wantErr || (r == nil) != (tc.wantErr != nil) {
				t.Fatalf("OpenAPIReader returned unexpected reader or error: %v", err)
			}
			if tc.wantErr == ErrInvalidField && searches != 0 {
				t.Fatal("invalid request reached storage")
			}
			if r != nil {
				pinnedToken := r.state.token
				if string(pinnedToken) != testAPIToken {
					t.Fatal("reader did not pin credential bytes")
				}
				alias := *r
				alias.Close()
				if !bytes.Equal(pinnedToken, make([]byte, len(pinnedToken))) {
					t.Fatal("Close did not clear pinned credential")
				}
				if result, err := r.Read(context.Background()); result != nil || err != ErrUnavailable {
					t.Fatal("closed reader allowed a read")
				}
			}
			if tc.entryKind == apiEntry && !bytes.Equal(tc.envelope, make([]byte, len(tc.envelope))) {
				t.Error("read did not clear the source envelope")
			}
		})
	}
	if reader, err := newModelReader(encodeAPIEnvelope(http.MethodGet, testAPIEndpoint, []byte(testAPIToken)), nil); reader != nil || err != ErrUnavailable {
		t.Fatal("model reader accepted a bound envelope")
	}
}

func TestAPIReaderProjectsOnlyStatusAndApprovedScalar(t *testing.T) {
	for _, tc := range []struct {
		name, method, field, body string
		status                    int
		want                      []string
	}{
		{"HEAD response", http.MethodHead, "", testAPIToken, 204, []string{"204"}},
		{"unselected response", http.MethodGet, "", testAPIToken, 200, []string{"200"}},
		{"redirect response", http.MethodGet, "state", testAPIToken, 307, []string{"307"}},
		{"upstream error", http.MethodGet, "state", testAPIToken, 503, []string{"503"}},
		{"identifier", http.MethodGet, "state", `{"state":"Ready-1","private":"` + testAPIToken + `"}`, 200, []string{"200", "Ready-1"}},
		{"bool", http.MethodGet, "state", `{"state":false}`, 200, []string{"200", "false"}},
		{"numeric lexeme", http.MethodGet, "state", `{"state":-1.2e+3}`, 200, []string{"200", "-1.2e+3"}},
		{"missing field", http.MethodGet, "state", `{"State":"ok"}`, 200, nil},
		{"duplicate field", http.MethodGet, "state", `{"state":"ok","\u0073tate":"other"}`, 200, nil},
		{"duplicate root key", http.MethodGet, "state", `{"state":"ok","other":1,"other":2}`, 200, nil},
		{"trailing value", http.MethodGet, "state", `{"state":"ok"}{}`, 200, nil},
		{"array", http.MethodGet, "state", `{"state":["ok"]}`, 200, nil},
		{"null", http.MethodGet, "state", `{"state":null}`, 200, nil},
		{"control", http.MethodGet, "state", `{"state":"new\nline"}`, 200, nil},
		{"non-ASCII", http.MethodGet, "state", `{"state":"café"}`, 200, nil},
		{"reflected token", http.MethodGet, "state", `{"state":"x-\u006f` + testAPIToken[1:] + `"}`, 200, nil},
		{"oversized body", http.MethodGet, "state", `{"state":"ok"}` + strings.Repeat(" ", maxAPIResponseBytes), 200, nil},
		{"oversized string", http.MethodGet, "state", `{"state":"` + strings.Repeat("a", maxAPIValueBytes+1) + `"}`, 200, nil},
		{"transport failure", http.MethodGet, "", "", 0, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			reader := &APIReader{state: &apiReaderState{
				token:    []byte(testAPIToken),
				method:   tc.method,
				endpoint: testAPIEndpoint,
				field:    tc.field,
				transport: modelRoundTripFunc(func(req *http.Request) (*http.Response, error) {
					calls++
					if req.Method != tc.method || req.URL.String() != testAPIEndpoint || req.Body != nil {
						t.Error("unexpected API request shape")
					}
					if req.Header.Get("Authorization") != "Bearer "+testAPIToken || len(req.Header) != 1 {
						t.Error("unexpected API request headers")
					}
					if _, ok := req.Context().Deadline(); !ok {
						t.Error("API request has no deadline")
					}
					if tc.status == 0 {
						return nil, errors.New(testAPIToken)
					}
					return &http.Response{
						StatusCode: tc.status,
						Header:     http.Header{"Location": {"https://unapproved.example.org/" + testAPIToken}},
						Body:       io.NopCloser(strings.NewReader(tc.body)),
					}, nil
				}),
			}}
			defer reader.Close()
			result, err := reader.Read(context.Background())
			if calls != 1 {
				t.Errorf("got %d requests, want 1", calls)
			}
			if tc.want == nil {
				if result != nil || err != ErrUnavailable {
					t.Fatal("unsafe response or transport failure was not suppressed")
				}
			} else if err != nil || !reflect.DeepEqual(tc.want, result) {
				t.Errorf("Read = %v, %v, want %v", result, err, tc.want)
			}
		})
	}
}

func TestAPIDialPinsOnceAndRejectsSpecialNetworks(t *testing.T) {
	const host = "api.example.com"
	for _, tc := range []struct {
		name      string
		addresses []string
		wantDial  string
	}{
		{"public IPv4", []string{"8.8.8.8", "2001:4860::1234"}, "8.8.8.8:443"},
		{"public IPv6", []string{"2606:4700::1234"}, "[2606:4700::1234]:443"},
		{"mixed addresses", []string{"8.8.8.8", "127.0.0.1"}, ""},
		{"loopback", []string{"::1"}, ""},
		{"private", []string{"192.168.1.1"}, ""},
		{"link-local", []string{"169.254.169.254"}, ""},
		{"Azure platform address", []string{"168.63.129.16"}, ""},
		{"carrier-grade NAT", []string{"100.100.100.200"}, ""},
		{"documentation", []string{"203.0.113.22"}, ""},
		{"broadcast", []string{"255.255.255.255"}, ""},
		{"mapped public IPv4", []string{"::ffff:8.8.8.8"}, ""},
		{"mapped private IPv4", []string{"::ffff:127.0.0.1"}, ""},
		{"6to4", []string{"2002:7f00:1::"}, ""},
		{"Teredo", []string{"2001:0:1111::"}, ""},
		{"NAT64", []string{"64:ff9b::a9fe:a9fe"}, ""},
		{"ISATAP", []string{"2606:4700::5efe:7f00:1"}, ""},
		{"ULA", []string{"fc00::1"}, ""},
		{"scoped", []string{"2606:4700::1%en0"}, ""},
		{"no addresses", nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lookups, dials := 0, 0
			dial := pinnedAPIDialer(host, func(ctx context.Context, network, name string) ([]netip.Addr, error) {
				lookups++
				if network != "ip" || name != host+"." {
					t.Error("resolver received a noncanonical host")
				}
				if _, ok := ctx.Deadline(); !ok {
					t.Error("resolution has no deadline")
				}
				addresses := make([]netip.Addr, 0, len(tc.addresses))
				for _, ip := range tc.addresses {
					addresses = append(addresses, netip.MustParseAddr(ip))
				}
				return addresses, nil
			}, func(_ context.Context, network, address string) (net.Conn, error) {
				dials++
				if network != "tcp" || address != tc.wantDial {
					t.Errorf("unexpected dial of %s %s", network, address)
				}
				conn, other := net.Pipe()
				other.Close()
				return conn, nil
			})
			if conn, err := dial(context.Background(), "tcp", host+":8443"); conn != nil || err != ErrUnavailable || lookups != 0 {
				t.Fatal("an unbound host or port reached DNS")
			}
			conn, err := dial(context.Background(), "tcp", host+":443")
			if tc.wantDial != "" {
				if conn == nil || err != nil || dials != 1 {
					t.Fatal("expected one connection to the pinned address")
				}
				conn.Close()
			} else if conn != nil || err != ErrUnavailable || dials != 0 {
				t.Fatal("blocked DNS answer reached the dialer")
			}
			if lookups != 1 {
				t.Errorf("got %d DNS lookups, want 1", lookups)
			}
		})
	}

	transport := newAPITransport(host)
	if transport.Proxy != nil || !transport.Protocols.HTTP1() || transport.Protocols.HTTP2() ||
		!transport.DisableKeepAlives || !transport.DisableCompression || transport.MaxResponseHeaderBytes <= 0 ||
		transport.TLSClientConfig.InsecureSkipVerify || transport.TLSClientConfig.ServerName != host {
		t.Fatal("transport does not enforce the pinned connection policy")
	}
}
