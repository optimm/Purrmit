package vault

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	modelListURL          = "https://api.openai.com/v1/models"
	modelListTimeout      = 10 * time.Second
	maxModelResponseBytes = 1 << 20
	maxModelHeaderBytes   = 32 << 10
	maxModelIDs           = 1024
	maxModelIDBytes       = 128
	maxModelTotalIDBytes  = 110 << 10
)

var (
	bearerTokenPattern = regexp.MustCompile(`^sk-[a-zA-Z0-9._~+/\-]+=*$`)
	modelIDPattern     = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:\-]*$`)
)

// ModelReader holds the pinned credential for the OpenAI model-list action.
type ModelReader struct {
	state *modelReaderState
}

type modelReaderState struct {
	mu     sync.RWMutex
	token  []byte
	client *http.Client
}

// OpenModelReader opens the managed Keychain entry after broker approval.
// The caller must close the reader when the approved action ends.
func (Store) OpenModelReader(name string) (*ModelReader, error) {
	if !ValidName(name) {
		return nil, ErrInvalidName
	}
	token, err := readKeychain(name, secretEntry)
	if err != nil {
		return nil, err
	}
	var protocols http.Protocols
	protocols.SetHTTP1(true)
	return newModelReader(token, &http.Transport{
		Protocols:              &protocols,
		DisableCompression:     true,
		DisableKeepAlives:      true,
		MaxResponseHeaderBytes: maxModelHeaderBytes,
	})
}

func newModelReader(token []byte, transport http.RoundTripper) (*ModelReader, error) {
	// The pilot checks the OpenAI key prefix to avoid sending an unrelated
	// vault entry. The prefix alone provides no assurance of token provenance.
	if len(token) == 0 || len(token) > MaxBytes || !bearerTokenPattern.Match(token) {
		clear(token)
		return nil, ErrUnavailable
	}
	return &ModelReader{state: &modelReaderState{
		token: token,
		client: &http.Client{
			Transport: transport,
			Timeout:   modelListTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}}, nil
}

// ListModels returns only the validated IDs from the fixed OpenAI model list.
func (r *ModelReader) ListModels(ctx context.Context) ([]string, error) {
	if r == nil || r.state == nil {
		return nil, ErrUnavailable
	}
	state := r.state
	state.mu.RLock()
	defer state.mu.RUnlock()
	if state.token == nil || ctx == nil || ctx.Err() != nil {
		return nil, ErrUnavailable
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, modelListURL, nil)
	if err != nil {
		return nil, ErrUnavailable
	}
	const prefix = "Bearer "
	authorization := prefix + string(state.token)
	req.Header.Set("Authorization", authorization)
	resp, err := state.client.Do(req)
	if err != nil {
		return nil, ErrUnavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, ErrUnavailable
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxModelResponseBytes+1))
	if err != nil || len(body) > maxModelResponseBytes {
		return nil, ErrUnavailable
	}
	var result struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &result); err != nil || result.Data == nil || len(result.Data) > maxModelIDs {
		return nil, ErrUnavailable
	}
	models := make([]string, 0, len(result.Data))
	totalIDBytes := 0
	for _, model := range result.Data {
		totalIDBytes += len(model.ID)
		if totalIDBytes > maxModelTotalIDBytes || len(model.ID) > maxModelIDBytes || !modelIDPattern.MatchString(model.ID) ||
			strings.Contains(model.ID, authorization[len(prefix):]) {
			return nil, ErrUnavailable
		}
		models = append(models, model.ID)
	}
	return models, nil
}

// Close clears the reader's pinned credential and prevents subsequent requests.
func (r *ModelReader) Close() {
	if r == nil || r.state == nil {
		return
	}
	state := r.state
	state.mu.Lock()
	defer state.mu.Unlock()
	clear(state.token)
	state.token = nil
}
