// Package mcpconfig installs a local MCP server entry for a desktop profile.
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

	"agent-security/internal/vault"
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
	if !vault.ValidName(name) || !filepath.IsAbs(executable) ||
		!utf8.ValidString(executable) || strings.ContainsRune(executable, 0) ||
		!filepath.IsAbs(path) || filepath.Clean(path) != path ||
		filepath.Dir(path) == path || strings.ContainsRune(path, 0) {
		return false, ErrInvalid
	}
	want := server{Command: executable, Args: []string{"agent", "profile", name}}
	switch agent {
	case "codex":
		return updateConfig(path, func(data []byte, _ bool) ([]byte, error) {
			return mergeTOML(data, name, want)
		})
	case "claude":
		if strings.Contains(executable, "${") {
			return false, ErrInvalid
		}
		want.Type = "stdio"
		return updateConfig(path, func(data []byte, exists bool) ([]byte, error) {
			return mergeJSON(data, exists, name, want)
		})
	default:
		return false, ErrInvalid
	}
}

func mergeTOML(data []byte, name string, want server) ([]byte, error) {
	var root map[string]any
	if !utf8.Valid(data) || toml.Unmarshal(data, &root) != nil {
		return nil, ErrInvalid
	}
	if namespace, exists := root["mcp_servers"]; exists {
		servers, ok := namespace.(map[string]any)
		if !ok {
			return nil, ErrConflict
		}
		if existing, exists := servers[name]; exists {
			exact := map[string]any{
				"command": want.Command,
				"args":    []any{want.Args[0], want.Args[1], want.Args[2]},
			}
			if reflect.DeepEqual(existing, exact) {
				return nil, nil
			}
			return nil, ErrConflict
		}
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

func mergeJSON(data []byte, exists bool, name string, want server) ([]byte, error) {
	root := make(map[string]json.RawMessage)
	if exists {
		if !utf8.Valid(data) || json.Unmarshal(data, &root) != nil || root == nil {
			return nil, ErrInvalid
		}
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.UseNumber()
		if !uniqueJSONKeys(decoder) {
			return nil, ErrInvalid
		}
	}
	servers := make(map[string]json.RawMessage)
	if raw, exists := root["mcpServers"]; exists {
		if json.Unmarshal(raw, &servers) != nil || servers == nil {
			return nil, ErrConflict
		}
	}
	if raw, exists := servers[name]; exists {
		var fields map[string]json.RawMessage
		var actual server
		if json.Unmarshal(raw, &fields) == nil && len(fields) == 3 &&
			json.Unmarshal(fields["type"], &actual.Type) == nil &&
			json.Unmarshal(fields["command"], &actual.Command) == nil &&
			json.Unmarshal(fields["args"], &actual.Args) == nil &&
			actual.Type == want.Type && actual.Command == want.Command && slices.Equal(actual.Args, want.Args) {
			return nil, nil
		}
		return nil, ErrConflict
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
	out, err := json.MarshalIndent(root, "", "  ")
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
