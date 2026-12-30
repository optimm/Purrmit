//go:build (darwin && !ios) || (linux && !android)

package mcpconfig

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"
	"golang.org/x/sys/unix"
)

func TestInstallCodex(t *testing.T) {
	path := filepath.Join(tempDir(t), "config.toml")
	original := "# user comment\nmodel = 'example'\n\n[mcp_servers.other]\ncommand = '/other'"
	executable := `/Applications/Purrmit "Desktop"\purrmit`
	writeConfig(t, path, original)

	added, err := Install("codex", path, "my-profile", executable)
	if err != nil || !added {
		t.Fatalf("Install = %v, %v", added, err)
	}
	content := readTestConfig(t, path)
	if !strings.HasPrefix(content, original) {
		t.Fatal("original TOML bytes changed")
	}
	var root struct {
		Servers map[string]server `toml:"mcp_servers"`
	}
	if err := toml.Unmarshal([]byte(content), &root); err != nil {
		t.Fatal(err)
	}
	entry := root.Servers["my-profile"]
	if entry.Command != executable || strings.Join(entry.Args, " ") != "agent profile my-profile" {
		t.Fatalf("unexpected entry: %+v", entry)
	}
	assertIdempotent(t, "codex", path, "my-profile", executable)
}

func TestInstallClaude(t *testing.T) {
	path := filepath.Join(tempDir(t), ".mcp.json")
	writeConfig(t, path, `{"mcpServers":{"other":{"type":"http","url":"https://example.test"}},"setting":[100000000000000000000000000000001,1e10000,true,null]}`)

	added, err := Install("claude", path, "profile", "/bin/example")
	if err != nil || !added {
		t.Fatalf("Install = %v, %v", added, err)
	}
	content := readTestConfig(t, path)
	for _, preserved := range []string{"100000000000000000000000000000001", "1e10000", "https://example.test", "true", "null"} {
		if !strings.Contains(content, preserved) {
			t.Errorf("missing preserved value %q", preserved)
		}
	}
	var root struct {
		Servers map[string]server `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(content), &root); err != nil {
		t.Fatal(err)
	}
	entry := root.Servers["profile"]
	if entry.Type != "stdio" || entry.Command != "/bin/example" ||
		strings.Join(entry.Args, " ") != "agent profile profile" {
		t.Fatalf("unexpected entry: %+v", entry)
	}
	assertIdempotent(t, "claude", path, "profile", "/bin/example")
}

func TestInstallCreatesPrivateConfig(t *testing.T) {
	for _, agent := range []string{"codex", "claude"} {
		t.Run(agent, func(t *testing.T) {
			dir := tempDir(t)
			path := filepath.Join(dir, "config")
			added, err := Install(agent, path, "profile", "/bin/example")
			if err != nil || !added {
				t.Fatalf("Install = %v, %v", added, err)
			}
			assertIdempotent(t, agent, path, "profile", "/bin/example")
			entries, err := os.ReadDir(dir)
			if err != nil || len(entries) != 1 {
				t.Fatalf("unexpected directory contents: %v, %v", entries, err)
			}
		})
	}
}

func TestCheckReportsStatusWithoutWriting(t *testing.T) {
	for _, tt := range []struct{ agent, emptyConfig string }{
		{"codex", "# user settings\nmodel = 'example'\n"},
		{"claude", `{"setting":true}`},
	} {
		t.Run(tt.agent, func(t *testing.T) {
			dir := tempDir(t)
			path := filepath.Join(dir, "config")
			check := func(executable, want string) {
				t.Helper()
				if got, err := Check(tt.agent, path, "profile", executable); got != want || err != nil {
					t.Fatalf("Check = %q, %v, want %q, nil", got, err, want)
				}
			}
			assertUnchanged := func(content string, before os.FileInfo) {
				t.Helper()
				after, err := os.Stat(path)
				if err != nil || !os.SameFile(before, after) || after.Mode() != before.Mode() ||
					!after.ModTime().Equal(before.ModTime()) || readTestConfig(t, path) != content {
					t.Fatal("Check changed the config")
				}
				entries, err := os.ReadDir(dir)
				if err != nil || len(entries) != 1 {
					t.Fatalf("unexpected directory contents: %v, %v", entries, err)
				}
			}

			check("/bin/example", "missing")
			if _, err := os.Lstat(path); !os.IsNotExist(err) {
				t.Fatalf("expected no config to be created, got %v", err)
			}
			writeConfig(t, path, tt.emptyConfig)
			before, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			check("/bin/example", "missing")
			assertUnchanged(tt.emptyConfig, before)

			if added, err := Install(tt.agent, path, "profile", "/bin/example"); !added || err != nil {
				t.Fatalf("Install = %v, %v", added, err)
			}
			content := readTestConfig(t, path)
			before, err = os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			check("/bin/example", "configured")
			check("/bin/other", "conflict")
			assertUnchanged(content, before)
		})
	}
}

func TestCheckDoesNotCreateDefaultCodexDir(t *testing.T) {
	parent := filepath.Join(tempDir(t), ".codex")
	path := filepath.Join(parent, "config.toml")
	if status, err := Check("codex", path, "profile", "/bin/example"); status != "missing" || err != nil {
		t.Fatalf("Check = %q, %v, want missing, nil", status, err)
	}
	if _, err := os.Lstat(parent); !os.IsNotExist(err) {
		t.Fatalf("expected no directory to be created, got %v", err)
	}
}

func TestEnsureDefaultCodexDir(t *testing.T) {
	home := tempDir(t)
	if err := EnsureDefaultCodexDir(home); err != nil {
		t.Fatal(err)
	}
	codex := filepath.Join(home, ".codex")
	info, err := os.Stat(codex)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		t.Fatalf("unexpected Codex directory: %v, %v", info, err)
	}
	if err := EnsureDefaultCodexDir(home); err != nil {
		t.Fatal(err)
	}
	other := tempDir(t)
	if err := os.Symlink(codex, filepath.Join(other, ".codex")); err != nil {
		t.Fatal(err)
	}
	if err := EnsureDefaultCodexDir(other); err != ErrUnavailable {
		t.Fatalf("EnsureDefaultCodexDir followed a symlink: %v", err)
	}
}

func TestInstallRejectsConflictsAndInvalidConfig(t *testing.T) {
	tests := []struct {
		name, agent, content string
		want                 error
	}{
		{"TOML extra field", "codex", "[mcp_servers.profile]\ncommand='/bin/example'\nargs=['agent','profile','profile']\nenabled=false", ErrConflict},
		{"TOML extra flags", "codex", "[mcp_servers.profile]\ncommand='/bin/example'\nargs=['agent','profile','profile','--extra']", ErrConflict},
		{"TOML scalar", "codex", "mcp_servers = true", ErrConflict},
		{"TOML inline table", "codex", "mcp_servers = {other = {command = '/bin/other'}}", ErrConflict},
		{"TOML duplicate", "codex", "model='one'\nmodel='two'", ErrInvalid},
		{"TOML corrupt", "codex", "token = [secret", ErrInvalid},
		{"JSON extra field", "claude", `{"mcpServers":{"profile":{"type":"stdio","command":"/bin/example","args":["agent","profile","profile"],"env":{}}}}`, ErrConflict},
		{"JSON scalar", "claude", `{"mcpServers":null}`, ErrConflict},
		{"JSON wrong casing", "claude", `{"mcpServers":{"profile":{"type":"stdio","Command":"/bin/example","args":["agent","profile","profile"]}}}`, ErrConflict},
		{"JSON duplicate", "claude", `{"mcpServers":{},"mcpServers":{}}`, ErrInvalid},
		{"JSON escaped duplicate", "claude", `{"unrelated":[{"a":1,"\u0061":2}]}`, ErrInvalid},
		{"JSON trailing data", "claude", `{}{}`, ErrInvalid},
		{"JSON corrupt", "claude", `{"token":[secret`, ErrInvalid},
		{"JSON wrong root", "claude", "null", ErrInvalid},
		{"JSON empty", "claude", "", ErrInvalid},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(tempDir(t), "config")
			writeConfig(t, path, tt.content)
			added, err := Install(tt.agent, path, "profile", "/bin/example")
			if added || err != tt.want {
				t.Fatalf("Install = %v, %v, want false, %v", added, err, tt.want)
			}
			wantStatus, wantErr := "", tt.want
			if tt.want == ErrConflict {
				wantStatus, wantErr = "conflict", nil
			}
			if tt.name == "TOML inline table" {
				wantStatus = "missing"
			}
			if status, err := Check(tt.agent, path, "profile", "/bin/example"); status != wantStatus || err != wantErr {
				t.Errorf("Check = %q, %v, want %q, %v", status, err, wantStatus, wantErr)
			}
			if got := readTestConfig(t, path); got != tt.content {
				t.Fatal("config changed on failure")
			}
		})
	}
}

func TestInstallRejectsUnsafePath(t *testing.T) {
	dir := tempDir(t)
	target := filepath.Join(dir, "target")
	writeConfig(t, target, "{}")
	link := filepath.Join(dir, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	dirLink := filepath.Join(dir, "dirlink")
	if err := os.Symlink(dir, dirLink); err != nil {
		t.Fatal(err)
	}
	dangling := filepath.Join(dir, "dangling")
	if err := os.Symlink(filepath.Join(dir, "absent"), dangling); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(dir, "pipe")
	if err := unix.Mkfifo(fifo, 0600); err != nil {
		t.Fatal(err)
	}
	oversized := filepath.Join(dir, "oversized")
	writeConfig(t, oversized, strings.Repeat(" ", maxConfigBytes+1))
	for _, path := range []string{
		link, filepath.Join(dirLink, "target"), filepath.Join(dirLink, "missing"),
		dangling, filepath.Join(dangling, "config"), filepath.Join(target, "config"),
		fifo, dir, oversized,
	} {
		added, err := Install("claude", path, "profile", "/bin/example")
		if added || err != ErrUnavailable {
			t.Errorf("Install(%q) = %v, %v, want false, %v", filepath.Base(path), added, err, ErrUnavailable)
		}
		if status, err := Check("claude", path, "profile", "/bin/example"); status != "" || err != ErrUnavailable {
			t.Errorf("Check(%q) = %q, %v, want empty status, %v", filepath.Base(path), status, err, ErrUnavailable)
		}
	}
	if got := readTestConfig(t, target); got != "{}" {
		t.Fatal("symlink target changed")
	}
}

func TestInstallRejectsInvalidArguments(t *testing.T) {
	path := filepath.Join(tempDir(t), "config")
	tests := []struct{ agent, path, name, executable string }{
		{"unknown", path, "profile", "/bin/example"},
		{"codex", path, "profile.name", "/bin/example"},
		{"codex", path, "profile", "bin/example"},
		{"codex", "config", "profile", "/bin/example"},
		{"codex", path, "profile", "/bin/example\x00"},
		{"claude", path, "profile", "/bin/${EXAMPLE}"},
	}
	for _, tt := range tests {
		if added, err := Install(tt.agent, tt.path, tt.name, tt.executable); added || err != ErrInvalid {
			t.Errorf("Install(%+v) = %v, %v", tt, added, err)
		}
		if status, err := Check(tt.agent, tt.path, tt.name, tt.executable); status != "" || err != ErrInvalid {
			t.Errorf("Check(%+v) = %q, %v", tt, status, err)
		}
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("expected no config to be created, got %v", err)
	}
}

func TestUpdateConfigDetectsConcurrentEdit(t *testing.T) {
	path := filepath.Join(tempDir(t), "config")
	writeConfig(t, path, "old")
	added, err := updateConfig(path, func(_ []byte, _ bool) ([]byte, error) {
		writeConfig(t, path, "new")
		return []byte("merged"), nil
	})
	if added || err != ErrConflict {
		t.Fatalf("updateConfig = %v, %v", added, err)
	}
	if got := readTestConfig(t, path); got != "new" {
		t.Fatal("concurrent edit was overwritten")
	}
}

func assertIdempotent(t *testing.T, agent, path, name, executable string) {
	t.Helper()
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if before.Mode().Perm() != 0600 {
		t.Errorf("config mode = %v, want 0600", before.Mode())
	}
	content := readTestConfig(t, path)
	if added, err := Install(agent, path, name, executable); added || err != nil {
		t.Fatalf("repeated Install = %v, %v", added, err)
	}
	after, err := os.Stat(path)
	if err != nil || !os.SameFile(before, after) || readTestConfig(t, path) != content {
		t.Fatal("repeated Install changed the file")
	}
}

func tempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func writeConfig(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

func readTestConfig(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
