// Package mcpconfig checks and installs local MCP server entries for desktop profiles.
package mcpconfig

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/optimm/Purrmit/internal/vault"
	"github.com/pelletier/go-toml/v2"
)

var (
	ErrConflict    = errors.New("MCP configuration conflicts with the requested entry")
	ErrInvalid     = errors.New("invalid MCP configuration")
	ErrUnavailable = errors.New("MCP configuration is unavailable")
)

// EnsureDefaultCodexDir creates the default config directory after a user
// approves installing the entry. Existing directory symlinks are rejected.
func EnsureDefaultCodexDir(home string) error {
	if !filepath.IsAbs(home) || filepath.Clean(home) != home || strings.ContainsRune(home, 0) {
		return ErrInvalid
	}
	return ensureDefaultCodexDir(home)
}

type server struct {
	Type    string   `json:"type,omitempty" toml:"-"`
	Command string   `json:"command" toml:"command"`
	Args    []string `json:"args" toml:"args"`
}

// Install adds an entry or reports that the exact entry was already present.
// The config's parent directory must already exist.
func Install(agent, path, name, executable string) (added bool, err error) {
	want, err := wantedServer(agent, path, name, executable)
	if err != nil {
		return false, err
	}
	if agent == "codex" {
		return updateConfig(path, func(data []byte, _ bool) ([]byte, error) {
			return mergeTOML(data, name, want)
		})
	}
	return updateConfig(path, func(data []byte, exists bool) ([]byte, error) {
		return mergeJSON(data, exists, name, want)
	})
}

// Check reports whether the exact entry is configured, missing, or conflicting.
func Check(agent, path, name, executable string) (string, error) {
	want, err := wantedServer(agent, path, name, executable)
	if err != nil {
		return "", err
	}
	data, exists, err := readConfigPath(path)
	if err != nil {
		return "", err
	}
	if !exists {
		return "missing", nil
	}
	var exact bool
	if agent == "codex" {
		exact, err = matchTOML(data, name, want)
	} else {
		var servers map[string]json.RawMessage
		_, servers, err = decodeJSON(data, true)
		if err == nil {
			exact, err = matchJSON(servers, name, want)
		}
	}
	switch {
	case err == ErrConflict:
		return "conflict", nil
	case err != nil:
		return "", err
	case exact:
		return "configured", nil
	default:
		return "missing", nil
	}
}

func wantedServer(agent, path, name, executable string) (server, error) {
	if !vault.ValidName(name) || !filepath.IsAbs(executable) ||
		!utf8.ValidString(executable) || strings.ContainsRune(executable, 0) ||
		!filepath.IsAbs(path) || filepath.Clean(path) != path ||
		filepath.Dir(path) == path || strings.ContainsRune(path, 0) {
		return server{}, ErrInvalid
	}
	want := server{Command: executable, Args: []string{"agent", "profile", name}}
	switch agent {
	case "codex":
	case "claude":
		if strings.Contains(executable, "${") {
			return server{}, ErrInvalid
		}
		want.Type = "stdio"
	default:
		return server{}, ErrInvalid
	}
	return want, nil
}

func matchTOML(data []byte, name string, want server) (bool, error) {
	var root map[string]any
	if !utf8.Valid(data) || toml.Unmarshal(data, &root) != nil {
		return false, ErrInvalid
	}
	if namespace, exists := root["mcp_servers"]; exists {
		servers, ok := namespace.(map[string]any)
		if !ok {
			return false, ErrConflict
		}
		if existing, exists := servers[name]; exists {
			exact := map[string]any{
				"command": want.Command,
				"args":    []any{want.Args[0], want.Args[1], want.Args[2]},
			}
			if reflect.DeepEqual(existing, exact) {
				return true, nil
			}
			return false, ErrConflict
		}
	}
	return false, nil
}

func mergeTOML(data []byte, name string, want server) ([]byte, error) {
	if exact, err := matchTOML(data, name, want); exact || err != nil {
		return nil, err
	}
	entry, err := toml.Marshal(want)
	if err != nil {
		return nil, ErrInvalid
	}
	out := bytes.Clone(data)
	if len(out) > 0 {
		if out[len(out)-1] != '\n' {
			out = append(out, '\n')
		}
		out = append(out, '\n')
	}
	out = append(out, "[mcp_servers."+name+"]\n"...)
	out = append(out, entry...)
	// A valid existing inline table can prevent appending a subtable.
	var merged map[string]any
	if toml.Unmarshal(out, &merged) != nil {
		return nil, ErrConflict
	}
	return out, nil
}

func decodeJSON(data []byte, exists bool) (map[string]json.RawMessage, map[string]json.RawMessage, error) {
	root := make(map[string]json.RawMessage)
	if exists {
		if !utf8.Valid(data) || json.Unmarshal(data, &root) != nil || root == nil {
			return nil, nil, ErrInvalid
		}
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.UseNumber()
		if !uniqueJSONKeys(decoder) {
			return nil, nil, ErrInvalid
		}
	}
	servers := make(map[string]json.RawMessage)
	if raw, exists := root["mcpServers"]; exists {
		if json.Unmarshal(raw, &servers) != nil || servers == nil {
			return nil, nil, ErrConflict
		}
	}
	return root, servers, nil
}

func matchJSON(servers map[string]json.RawMessage, name string, want server) (bool, error) {
	if raw, exists := servers[name]; exists {
		var fields map[string]json.RawMessage
		var actual server
		if json.Unmarshal(raw, &fields) == nil && len(fields) == 3 &&
			json.Unmarshal(fields["type"], &actual.Type) == nil &&
			json.Unmarshal(fields["command"], &actual.Command) == nil &&
			json.Unmarshal(fields["args"], &actual.Args) == nil &&
			actual.Type == want.Type && actual.Command == want.Command && slices.Equal(actual.Args, want.Args) {
			return true, nil
		}
		return false, ErrConflict
	}
	return false, nil
}

func mergeJSON(data []byte, exists bool, name string, want server) ([]byte, error) {
	root, servers, err := decodeJSON(data, exists)
	if err != nil {
		return nil, err
	}
	if exact, err := matchJSON(servers, name, want); exact || err != nil {
		return nil, err
	}
	entry, err := json.Marshal(want)
	if err != nil {
		return nil, ErrInvalid
	}
	servers[name] = entry
	raw, err := json.Marshal(servers)
	if err != nil {
		return nil, ErrInvalid
	}
	root["mcpServers"] = raw
	out, err := json.Marshal(root)
	if err != nil {
		return nil, ErrInvalid
	}
	return append(out, '\n'), nil
}

// uniqueJSONKeys consumes one syntactically valid value and checks every object.
func uniqueJSONKeys(decoder *json.Decoder) bool {
	token, err := decoder.Token()
	if err != nil {
		return false
	}
	switch token {
	case json.Delim('{'):
		seen := make(map[string]struct{})
		for decoder.More() {
			token, err := decoder.Token()
			key, ok := token.(string)
			if err != nil || !ok {
				return false
			}
			if _, exists := seen[key]; exists {
				return false
			}
			seen[key] = struct{}{}
			if !uniqueJSONKeys(decoder) {
				return false
			}
		}
	case json.Delim('['):
		for decoder.More() {
			if !uniqueJSONKeys(decoder) {
				return false
			}
		}
	default:
		return true
	}
	_, err = decoder.Token()
	return err == nil
}

const maxConfigBytes = 1 << 20

func readBounded(reader io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(reader, maxConfigBytes+1))
	if err != nil || len(data) > maxConfigBytes {
		return nil, ErrUnavailable
	}
	return data, nil
}
