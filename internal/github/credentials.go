package github

import (
	"bytes"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"regexp"
	"strconv"
	"time"
)

const maxPEMBytes = 16 << 10

var validBearer = regexp.MustCompile(`^[A-Za-z0-9._~-]+$`)

func (a *appAdapter) authenticate() error {
	if !a.authAttempted {
		a.authAttempted = true
		return a.installationToken()
	}
	if a.token == "" || !a.tokenExpiry.After(a.now()) {
		a.token = ""
		return errAppToken
	}
	return nil
}

func (a *appAdapter) installationToken() error {
	key, err := a.loadKey(a.cfg.AppID)
	if err != nil {
		clear(key)
		return errAppKey
	}
	jwt, err := signJWT(key, a.cfg.AppID, a.now())
	clear(key)
	if err != nil {
		return err
	}

	permissions := map[string]string{"pull_requests": "read"}
	if a.checks {
		permissions["checks"] = "read"
	}
	payload, err := json.Marshal(struct {
		RepositoryIDs []int64           `json:"repository_ids"`
		Permissions   map[string]string `json:"permissions"`
	}{[]int64{a.cfg.RepositoryID}, permissions})
	if err != nil {
		return errAppToken
	}
	path := "/app/installations/" + strconv.FormatInt(a.cfg.InstallationID, 10) + "/access_tokens"
	body, headers, _, err := a.exchange(http.MethodPost, path, "", jwt, bytes.NewReader(payload), http.StatusCreated)
	if err != nil || len(headers.Values("Link")) != 0 {
		return errAppToken
	}
	defer clear(body)

	var token struct {
		Value        string            `json:"token"`
		ExpiresAt    time.Time         `json:"expires_at"`
		Repositories []repository      `json:"repositories"`
		Permissions  map[string]string `json:"permissions"`
	}
	if json.Unmarshal(body, &token) != nil || len(token.Repositories) != 1 ||
		!a.matches(token.Repositories[0]) || !matchesPermissions(token.Permissions, permissions) ||
		len(token.Value) > 4096 || !validBearer.MatchString(token.Value) {
		return errAppToken
	}
	ttl := token.ExpiresAt.Sub(a.now())
	if ttl <= 0 || ttl > time.Hour+time.Minute {
		return errAppToken
	}

	a.token = token.Value
	a.tokenExpiry = token.ExpiresAt
	return nil
}

func matchesPermissions(granted, requested map[string]string) bool {
	for permission, level := range requested {
		if granted[permission] != level {
			return false
		}
	}
	for permission, level := range granted {
		// GitHub includes its mandatory read-only repository metadata access.
		if _, expected := requested[permission]; !expected && (permission != "metadata" || level != "read") {
			return false
		}
	}
	return true
}

func signJWT(keyPEM []byte, appID int64, now time.Time) (string, error) {
	key, err := parseRSAKey(keyPEM)
	if err != nil {
		return "", err
	}
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	claims, err := json.Marshal(struct {
		Issuer string `json:"iss"`
		Issued int64  `json:"iat"`
		Expiry int64  `json:"exp"`
	}{strconv.FormatInt(appID, 10), now.Add(-time.Minute).Unix(), now.Add(5 * time.Minute).Unix()})
	if err != nil {
		return "", errAppKey
	}
	unsigned := header + "." + base64.RawURLEncoding.EncodeToString(claims)
	digest := sha256.Sum256([]byte(unsigned))
	sig, err := rsa.SignPKCS1v15(nil, key, crypto.SHA256, digest[:])
	if err != nil {
		return "", errAppKey
	}
	return unsigned + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

func parseRSAKey(keyPEM []byte) (*rsa.PrivateKey, error) {
	data := bytes.TrimSpace(keyPEM)
	if len(data) > maxPEMBytes || !bytes.HasPrefix(data, []byte("-----BEGIN ")) {
		return nil, errAppKey
	}
	block, rest := pem.Decode(data)
	if block == nil {
		return nil, errAppKey
	}
	defer clear(block.Bytes)
	if len(bytes.TrimSpace(rest)) != 0 || len(block.Headers) != 0 {
		return nil, errAppKey
	}

	var key *rsa.PrivateKey
	switch block.Type {
	case "RSA PRIVATE KEY":
		key, _ = x509.ParsePKCS1PrivateKey(block.Bytes)
	case "PRIVATE KEY":
		parsed, _ := x509.ParsePKCS8PrivateKey(block.Bytes)
		key, _ = parsed.(*rsa.PrivateKey)
	}
	if key == nil || key.N.BitLen() < 2048 || key.N.BitLen() > 8192 || key.Validate() != nil {
		return nil, errAppKey
	}
	return key, nil
}
