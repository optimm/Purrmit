//go:build (darwin && !ios) || (linux && !android)

package agentprofile

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func testProfile(name string) Profile {
	return Profile{Name: name, Agent: AgentCodex, Credential: "key_1", Action: ActionModelsList, Cap: 10, Minutes: 15}
}

func profileFields(p Profile) Profile {
	p.generation = [16]byte{}
	return p
}

func TestProfileLifecycle(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if profiles, err := List(); err != nil || profiles == nil || len(profiles) != 0 {
		t.Fatalf("empty list = %v, %v", profiles, err)
	}
	if _, err := Load("missing"); err != ErrNotFound {
		t.Fatalf("missing load = %v", err)
	}
	if err := Delete("missing"); err != ErrNotFound {
		t.Fatalf("missing delete = %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".purrmit")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("read or delete created a store: %v", err)
	}
	alpha, beta := testProfile("alpha"), testProfile("beta")
	for _, p := range []Profile{beta, alpha} {
		if err := Create(p); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(home, ".purrmit", "profiles", ".DS_Store"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	duplicate := alpha
	duplicate.Credential = "key_2"
	if err := Create(duplicate); err != ErrExists {
		t.Fatalf("duplicate create = %v", err)
	}
	if profiles, err := List(); err != nil || !slices.EqualFunc(profiles, []Profile{alpha, beta}, func(a, b Profile) bool {
		return profileFields(a) == b
	}) {
		t.Fatalf("list = %v, %v", profiles, err)
	}
	for suffix, mode := range map[string]os.FileMode{
		".purrmit": 0700, ".purrmit/profiles": 0700, ".purrmit/profiles/alpha.json": 0600,
	} {
		info, err := os.Stat(filepath.Join(home, suffix))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != mode {
			t.Fatalf("mode = %o, want %o", info.Mode().Perm(), mode)
		}
	}
	first, err := Load("alpha")
	if err != nil {
		t.Fatal(err)
	}
	if err := Delete("alpha"); err != nil {
		t.Fatal(err)
	}
	if _, err := Load("alpha"); err != ErrNotFound {
		t.Fatalf("deleted profile load = %v", err)
	}
	if err := Create(first); err != nil {
		t.Fatal(err)
	}
	if second, err := Load("alpha"); err != nil || profileFields(second) != alpha || second == first {
		t.Fatalf("recreated profile should have a fresh generation: %v", err)
	}
	if p, err := Load("beta"); err != nil || profileFields(p) != beta {
		t.Fatalf("unrelated profile load = %v, %v", p, err)
	}
}

func TestLegacyProfileBytesAndAPIRoundTrip(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	const legacy = `{"Name":"legacy","Agent":"codex","Credential":"key_1","Action":"openai.models.list","Cap":10,"Minutes":15,"Generation":"00000000000000000000000000000000"}`
	record := storedProfile{Profile: testProfile("legacy"), Generation: strings.Repeat("0", 32)}
	if canonical, err := json.Marshal(record); err != nil || string(canonical) != legacy {
		t.Fatalf("legacy canonical bytes changed: %s, %v", canonical, err)
	}
	api := Profile{Name: "api", Agent: AgentClaude, Credential: "key_1", Action: ActionAPIRead, Cap: 2, Minutes: 5,
		Method: "GET", Endpoint: "https://api.example.com/v1/status", Field: "service_state", RequireTouchID: true}
	if err := Create(api); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, ".purrmit", "profiles")
	if err := os.WriteFile(filepath.Join(dir, "legacy.json"), []byte(legacy+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, want := range []Profile{record.Profile, api} {
		if got, err := Load(want.Name); err != nil || profileFields(got) != want {
			t.Fatalf("Load(%q) = %+v, %v", want.Name, got, err)
		}
	}
	apiPath := filepath.Join(dir, "api.json")
	data, err := os.ReadFile(apiPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, replacement := range [][2]string{
		{`"Method":`, `"method":`},
		{`"RequireTouchID":true`, `"requireTouchID":true`},
		{`"RequireTouchID":true`, `"RequireTouchID":false`},
	} {
		if err := os.WriteFile(apiPath, []byte(strings.Replace(string(data), replacement[0], replacement[1], 1)), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(api.Name); err != ErrUnavailable {
			t.Fatalf("accepted noncanonical API schema with %s: %v", replacement[1], err)
		}
	}
}

func TestProfileRejectsInvalidInput(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, alter := range []func(*Profile){
		func(p *Profile) { p.Name = "../escape" },
		func(p *Profile) { p.Credential = "invalid credential" },
		func(p *Profile) { p.Agent = "another" },
		func(p *Profile) { p.Action = "another.action" },
		func(p *Profile) { p.Cap = 0 },
		func(p *Profile) { p.Cap = 11 },
		func(p *Profile) { p.Minutes = 0 },
		func(p *Profile) { p.Minutes = 16 },
	} {
		p := testProfile("profile")
		alter(&p)
		if err := Create(p); err != ErrInvalid {
			t.Errorf("invalid create = %v", err)
		}
	}
	if _, err := Load("../escape"); err != ErrInvalid {
		t.Errorf("invalid load = %v", err)
	}
	if err := Delete("../escape"); err != ErrInvalid {
		t.Errorf("invalid delete = %v", err)
	}
}

func TestValidateAPIProfileScope(t *testing.T) {
	const endpoint = "https://api.example.com/v1/status"
	for _, tc := range []struct {
		action, method, endpoint, field string
		valid                           bool
	}{
		{ActionAPIRead, "GET", endpoint, "service_state", true},
		{ActionAPIRead, "GET", endpoint, "", true},
		{ActionAPIRead, "HEAD", endpoint, "", true},
		{ActionAPIRead, "HEAD", endpoint, "service_state", false},
		{ActionAPIRead, "GET", endpoint, "nested.value", false},
		{ActionAPIRead, "GET", endpoint + "?change=true", "", false},
		{ActionAPIRead, "POST", endpoint, "", false},
		{ActionAPIRead, "GET", "", "", false},
		{ActionModelsList, "GET", "", "", false},
		{ActionModelsList, "", endpoint, "", false},
		{ActionModelsList, "", "", "service_state", false},
	} {
		p := testProfile("example")
		p.Action, p.Method, p.Endpoint, p.Field = tc.action, tc.method, tc.endpoint, tc.field
		if err := Validate(p); (err == nil) != tc.valid {
			t.Errorf("Validate(%+v) = %v, valid=%t", p, err, tc.valid)
		}
	}
}

func TestUnsafeProfileStorage(t *testing.T) {
	for _, tt := range []struct {
		name  string
		alter func(path string) error
	}{
		{"data symlink", func(path string) error {
			target := path + ".target"
			if err := os.Rename(path, target); err != nil {
				return err
			}
			return os.Symlink(target, path)
		}},
		{"hard link", func(path string) error { return os.Link(path, path+".link") }},
		{"public file", func(path string) error { return os.Chmod(path, 0644) }},
		{"public directory", func(path string) error { return os.Chmod(filepath.Dir(path), 0755) }},
		{"symlink directory", func(path string) error {
			dir := filepath.Dir(path)
			target := dir + "-target"
			if err := os.Rename(dir, target); err != nil {
				return err
			}
			return os.Symlink(target, dir)
		}},
		{"oversized file", func(path string) error { return os.WriteFile(path, []byte(strings.Repeat(" ", maxBytes+1)), 0600) }},
		{"unexpected field", func(path string) error {
			return os.WriteFile(path, []byte(`{"Name":"profile","Agent":"codex","Credential":"key_1","Action":"openai.models.list","Cap":10,"Minutes":15,"Generation":"00000000000000000000000000000000","Secret":"unexpected"}`), 0600)
		}},
		{"duplicate field", func(path string) error {
			return os.WriteFile(path, []byte(`{"Name":"profile","Agent":"codex","Credential":"key_1","Action":"openai.models.list","Cap":10,"Minutes":15,"Generation":"00000000000000000000000000000000","Name":"profile"}`), 0600)
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			if err := Create(testProfile("profile")); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(home, ".purrmit", "profiles", "profile.json")
			if err := tt.alter(path); err != nil {
				t.Fatal(err)
			}
			if _, err := Load("profile"); err != ErrUnavailable {
				t.Errorf("unsafe load = %v", err)
			}
			if profiles, err := List(); profiles != nil || err != ErrUnavailable {
				t.Errorf("unsafe list = %v, %v", profiles, err)
			}
			if err := Delete("profile"); err != ErrUnavailable {
				t.Errorf("unsafe delete = %v", err)
			}
		})
	}
}

func TestConcurrentProfileCreate(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	a, b := testProfile("profile"), testProfile("profile")
	b.Credential = "other"
	type result struct {
		p   Profile
		err error
	}
	results := make(chan result, 2)
	for _, p := range []Profile{a, b} {
		go func() { results <- result{p, Create(p)} }()
	}
	first, second := <-results, <-results
	if first.err == ErrExists {
		first, second = second, first
	}
	if first.err != nil || second.err != ErrExists {
		t.Fatalf("concurrent create = %v, %v", first.err, second.err)
	}
	if p, err := Load("profile"); profileFields(p) != first.p || err != nil {
		t.Fatalf("load after concurrent creation = %v, %v", p, err)
	}
}

func TestHeldProfileLockFailsPromptly(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	p := testProfile("profile")
	if err := Create(p); err != nil {
		t.Fatal(err)
	}
	dir, err := openProfiles(false, true)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	if err := unix.Flock(int(dir.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	done := make(chan error, 1)
	go func() {
		_, err := Load(p.Name)
		done <- err
	}()
	select {
	case err := <-done:
		if err != ErrUnavailable {
			t.Fatalf("load under held lock = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatalf("load still blocked by held lock after %v", time.Since(start))
	}
}
