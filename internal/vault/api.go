package vault

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// MinAPITokenBytes and MaxAPITokenBytes bound the raw bearer token.
	MinAPITokenBytes = 8
	MaxAPITokenBytes = 2048

	maxAPIEndpointBytes = 200
	maxAPIValueBytes    = 64
	maxAPIResponseBytes = 64 << 10
	apiTimeout          = 10 * time.Second
	apiEnvelopeVersion  = "purrmit-api-v1\x00"
)

var (
	ErrInvalidEndpoint = errors.New("invalid API method or endpoint")
	ErrInvalidField    = errors.New("invalid API response field")

	dnsLabelPattern  = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
	pathPiecePattern = regexp.MustCompile(`^[A-Za-z0-9._~-]+$`)
	apiTokenPattern  = regexp.MustCompile(`^[A-Za-z0-9._~+/-]+=*$`)
	apiFieldPattern  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)
	apiValuePattern  = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,63}$`)
)

// ValidEndpoint reports whether the method and canonical public HTTPS URL are
// suitable for a bound API entry. DNS answers are checked at connection time.
func ValidEndpoint(method, endpoint string) bool {
	return apiEndpointHost(method, endpoint) != ""
}

func apiEndpointHost(method, endpoint string) string {
	if (method != http.MethodGet && method != http.MethodHead) || len(endpoint) > maxAPIEndpointBytes {
		return ""
	}
	rest, ok := strings.CutPrefix(endpoint, "https://")
	host, path, hasPath := strings.Cut(rest, "/")
	if !ok || !hasPath {
		return ""
	}

	labels := strings.Split(host, ".")
	if len(labels) < 2 {
		return ""
	}
	for _, label := range labels {
		if !dnsLabelPattern.MatchString(label) {
			return ""
		}
	}
	tld := labels[len(labels)-1]
	if tld[0] < 'a' || tld[0] > 'z' {
		return ""
	}
	switch tld {
	case "alt", "arpa", "example", "internal", "invalid", "local", "localhost", "onion", "test":
		return ""
	}

	// Root and a single trailing slash are distinct, valid endpoint paths.
	if path == "" {
		return host
	}
	for _, piece := range strings.Split(strings.TrimSuffix(path, "/"), "/") {
		if piece == "." || piece == ".." || !pathPiecePattern.MatchString(piece) {
			return ""
		}
	}
	return host
}

// ValidField reports whether field is a single top-level JSON identifier.
func ValidField(field string) bool {
	return apiFieldPattern.MatchString(field)
}

// AddAPI creates a typed vault entry bound to an exact method and endpoint.
// The caller retains ownership of token.
func (Store) AddAPI(name, method, endpoint string, token []byte) error {
	if !ValidName(name) {
		return ErrInvalidName
	}
	if !ValidEndpoint(method, endpoint) {
		return ErrInvalidEndpoint
	}
	if !validAPIToken(token) {
		return ErrInvalidSecret
	}
	envelope := encodeAPIEnvelope(method, endpoint, token)
	defer clear(envelope)
	if len(envelope) > MaxBytes {
		return ErrInvalidSecret
	}
	return addKeychain(name, envelope, apiEntry)
}

func validAPIToken(token []byte) bool {
	return len(token) >= MinAPITokenBytes && len(token) <= MaxAPITokenBytes && apiTokenPattern.Match(token)
}

func encodeAPIEnvelope(method, endpoint string, token []byte) []byte {
	envelope := make([]byte, 0, len(apiEnvelopeVersion)+len(method)+len(endpoint)+len(token)+2)
	envelope = append(envelope, apiEnvelopeVersion...)
	envelope = append(envelope, method...)
	envelope = append(envelope, 0)
	envelope = append(envelope, endpoint...)
	envelope = append(envelope, 0)
	return append(envelope, token...)
}

// APIReader holds the pinned credential and the fixed shape of an approved API read.
type APIReader struct {
	state *apiReaderState
}

type apiReaderState struct {
	mu        sync.RWMutex
	token     []byte
	method    string
	endpoint  string
	field     string
	transport http.RoundTripper
}

// OpenAPIReader opens a typed Keychain entry whose method and endpoint match
// the approved read. The caller must close the reader when the read ends.
func (Store) OpenAPIReader(name, method, endpoint, field string) (*APIReader, error) {
	return openAPIReader(name, method, endpoint, field, readKeychain)
}

func openAPIReader(name, method, endpoint, field string, read func(string, entryKind) ([]byte, error)) (*APIReader, error) {
	if !ValidName(name) {
		return nil, ErrInvalidName
	}
	host := apiEndpointHost(method, endpoint)
	if host == "" {
		return nil, ErrInvalidEndpoint
	}
	if field != "" && (method != http.MethodGet || !ValidField(field)) {
		return nil, ErrInvalidField
	}
	envelope, err := read(name, apiEntry)
	if err != nil {
		return nil, err
	}
	defer clear(envelope)
	if len(envelope) > MaxBytes {
		return nil, ErrUnavailable
	}
	rest, versionOK := bytes.CutPrefix(envelope, []byte(apiEnvelopeVersion))
	storedMethod, rest, methodOK := bytes.Cut(rest, []byte{0})
	storedEndpoint, token, endpointOK := bytes.Cut(rest, []byte{0})
	if !versionOK || !methodOK || !endpointOK || string(storedMethod) != method ||
		string(storedEndpoint) != endpoint || !validAPIToken(token) {
		return nil, ErrUnavailable
	}
	return &APIReader{state: &apiReaderState{
		token:     bytes.Clone(token),
		method:    method,
		endpoint:  endpoint,
		field:     field,
		transport: newAPITransport(host),
	}}, nil
}

// Read returns the numeric HTTP status, followed by the approved scalar field
// when requested and the HTTP status is successful.
func (r *APIReader) Read(ctx context.Context) ([]string, error) {
	if r == nil || r.state == nil || ctx == nil || ctx.Err() != nil {
		return nil, ErrUnavailable
	}
	state := r.state
	state.mu.RLock()
	defer state.mu.RUnlock()
	if state.token == nil {
		return nil, ErrUnavailable
	}

	ctx, cancel := context.WithTimeout(ctx, apiTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, state.method, state.endpoint, nil)
	if err != nil {
		return nil, ErrUnavailable
	}
	req.Header.Set("Authorization", "Bearer "+string(state.token))
	// RoundTrip performs a single exchange, without handling redirect locations.
	resp, err := state.transport.RoundTrip(req)
	if err != nil {
		return nil, ErrUnavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode < 100 || resp.StatusCode > 599 {
		return nil, ErrUnavailable
	}
	result := []string{strconv.Itoa(resp.StatusCode)}
	if state.field == "" || resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return result, nil
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxAPIResponseBytes+1))
	defer clear(body)
	if err != nil || len(body) > maxAPIResponseBytes {
		return nil, ErrUnavailable
	}
	value, ok := apiFieldValue(body, state.field)
	if !ok || strings.Contains(value, string(state.token)) {
		return nil, ErrUnavailable
	}
	return append(result, value), nil
}

func apiFieldValue(body []byte, field string) (string, bool) {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if delimiter, err := decoder.Token(); err != nil || delimiter != json.Delim('{') {
		return "", false
	}
	seen := make(map[string]struct{})
	var selected json.RawMessage
	defer func() { clear(selected) }()
	for decoder.More() {
		token, err := decoder.Token()
		key, ok := token.(string)
		if err != nil || !ok {
			return "", false
		}
		if _, duplicate := seen[key]; duplicate {
			return "", false
		}
		seen[key] = struct{}{}
		var raw json.RawMessage
		if err := decoder.Decode(&raw); err != nil {
			return "", false
		}
		if key == field {
			selected = raw
		} else {
			clear(raw)
		}
	}
	if delimiter, err := decoder.Token(); err != nil || delimiter != json.Delim('}') {
		return "", false
	}
	if _, err := decoder.Token(); err != io.EOF || len(selected) == 0 {
		return "", false
	}

	scalar := json.NewDecoder(bytes.NewReader(selected))
	scalar.UseNumber()
	value, err := scalar.Token()
	if err != nil {
		return "", false
	}
	switch value := value.(type) {
	case bool:
		return strconv.FormatBool(value), true
	case json.Number:
		return value.String(), len(value) <= maxAPIValueBytes
	case string:
		return value, apiValuePattern.MatchString(value)
	default:
		return "", false
	}
}

// Close clears the pinned credential and prevents subsequent requests.
func (r *APIReader) Close() {
	if r == nil || r.state == nil {
		return
	}
	state := r.state
	state.mu.Lock()
	defer state.mu.Unlock()
	clear(state.token)
	state.token = nil
}
