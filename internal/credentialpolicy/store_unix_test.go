//go:build (darwin && !ios) || (linux && !android)

package credentialpolicy

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func samplePolicy() Policy {
	return Policy{Credential: "key_1", Agent: AgentEither, Action: ActionModelsList, Cap: 10, Minutes: 15}
}

func TestPolicyLifecycle(t *testing.T) {
	s := store{home: t.TempDir()}
	p := samplePolicy()
	if got, err := s.load(p.Credential); got != nil || err != nil {
		t.Fatalf("missing load = %v, %v", got, err)
	}
	if err := s.remove(p.Credential); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(s.home, ".purrmit")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing load or remove created the store: %v", err)
	}
	if err := s.save(p); err != nil {
		t.Fatal(err)
	}
	other := p
	other.Credential = "key_2"
	if err := s.save(other); err != nil {
		t.Fatal(err)
	}
	p.Agent = AgentBlocked
	p.Action = ActionAPIRead
	p.Cap = 1
	p.Minutes = 1
	p.RequireTouchID = true
	if err := s.save(p); err != nil {
		t.Fatal(err)
	}
	if got, err := s.load(p.Credential); err != nil || got == nil || *got != p {
		t.Fatalf("updated load = %v, %v", got, err)
	}
	root := filepath.Join(s.home, ".purrmit")
	directory := filepath.Join(root, policyDirectory)
	for path, mode := range map[string]os.FileMode{
		root: 0700, directory: 0700, filepath.Join(directory, p.Credential+fileSuffix): 0600,
	} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != mode {
			t.Fatalf("%s has mode %o, want %o", path, got, mode)
		}
	}
	if err := s.remove(p.Credential); err != nil {
		t.Fatal(err)
	}
	if got, err := s.load(p.Credential); got != nil || err != nil {
		t.Fatalf("removed load = %v, %v", got, err)
	}
	if got, err := s.load(other.Credential); err != nil || got == nil || *got != other {
		t.Fatalf("unrelated load = %v, %v", got, err)
	}
}

func TestPolicyValidation(t *testing.T) {
	for _, agent := range []string{AgentCodex, AgentClaude, AgentEither, AgentBlocked} {
		p := samplePolicy()
		p.Agent = agent
		if err := Validate(p); err != nil {
			t.Errorf("valid agent %q: %v", agent, err)
		}
	}
	for _, mutate := range []func(*Policy){
		func(p *Policy) { p.Credential = "../escape" },
		func(p *Policy) { p.Agent = "unverified" },
		func(p *Policy) { p.Action = "api.write" },
		func(p *Policy) { p.Cap = 0 },
		func(p *Policy) { p.Cap = 11 },
		func(p *Policy) { p.Minutes = 0 },
		func(p *Policy) { p.Minutes = 16 },
	} {
		p := samplePolicy()
		p.Agent = AgentBlocked
		mutate(&p)
		if err := Save(p); err != ErrInvalid {
			t.Errorf("invalid save %+v = %v", p, err)
		}
	}
	if _, err := Load("../escape"); err != ErrInvalid {
		t.Errorf("invalid load = %v", err)
	}
	if err := Remove("../escape"); err != ErrInvalid {
		t.Errorf("invalid remove = %v", err)
	}
}

func TestPolicyStoreRejectsUnsafeStorage(t *testing.T) {
	symlink := func(path string) error {
		target := path + "-target"
		if err := os.Rename(path, target); err != nil {
			return err
		}
		return os.Symlink(target, path)
	}
	for _, tc := range []struct {
		name   string
		change func(path string) error
	}{
		{"file symlink", symlink},
		{"directory symlink", func(path string) error { return symlink(filepath.Dir(path)) }},
		{"hard link", func(path string) error { return os.Link(path, path+"-link") }},
		{"public file", func(path string) error { return os.Chmod(path, 0644) }},
		{"public directory", func(path string) error { return os.Chmod(filepath.Dir(path), 0755) }},
		{"writable home", func(path string) error { return os.Chmod(filepath.Dir(filepath.Dir(filepath.Dir(path))), 0777) }},
		{"oversized", func(path string) error { return os.WriteFile(path, []byte(strings.Repeat(" ", maxBytes+1)), 0600) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := store{home: t.TempDir()}
			p := samplePolicy()
			if err := s.save(p); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(s.home, ".purrmit", policyDirectory, p.Credential+fileSuffix)
			if err := tc.change(path); err != nil {
				t.Fatal(err)
			}
			assertUnavailable(t, s, p)
		})
	}
}

func TestPolicyStoreRejectsNoncanonicalRecords(t *testing.T) {
	s := store{home: t.TempDir()}
	p := samplePolicy()
	if err := s.save(p); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(s.home, ".purrmit", policyDirectory, p.Credential+fileSuffix)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, from, to string
	}{
		{"wrong label", `"key_1"`, `"key_2"`},
		{"unknown agent", `"either"`, `"unverified"`},
		{"unknown field", `"Cap":10`, `"Cap":10,"Other":true`},
		{"duplicate field", `"Cap":10`, `"Cap":10,"Cap":10`},
		{"field case", `"Credential":`, `"credential":`},
		{"missing bool", `,"RequireTouchID":false`, ``},
		{"null bool", `"RequireTouchID":false`, `"RequireTouchID":null`},
		{"trailing object", `}`, `}{}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(path, []byte(strings.Replace(string(data), tc.from, tc.to, 1)), 0600); err != nil {
				t.Fatal(err)
			}
			assertUnavailable(t, s, p)
		})
	}
}

func assertUnavailable(t *testing.T, s store, p Policy) {
	t.Helper()
	if got, err := s.load(p.Credential); got != nil || err != ErrUnavailable {
		t.Errorf("unsafe load = %v, %v", got, err)
	}
	if err := s.save(p); err != ErrUnavailable {
		t.Errorf("unsafe save = %v", err)
	}
	if err := s.remove(p.Credential); err != ErrUnavailable {
		t.Errorf("unsafe remove = %v", err)
	}
}
