//go:build (darwin && !ios) || (linux && !android)

package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
)

func TestCredentialReminderDates(t *testing.T) {
	for _, date := range []string{"", "0001-01-01", "2000-02-29", "2026-12-30", "9999-12-31"} {
		if !validReminderDate(date) {
			t.Errorf("rejected %q", date)
		}
	}
	for _, date := range []string{"0000-01-01", "10000-01-01", "1900-02-29", "2026-02-29", "2026-06-31", "2026-1-01", "2026-01-1", "2026-01- 1", "2026-01-01T00:00:00Z", "2026-13-01", " 2026-01-01"} {
		if validReminderDate(date) {
			t.Errorf("accepted %q", date)
		}
	}
}

func TestCredentialReminderLifecycle(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".purrmit")
	path := filepath.Join(dir, reminderFile)
	app := newApp("unused", true)
	t.Cleanup(app.close)
	names := []string{"beta", "alpha"}
	listCalls := 0
	app.credentials = &credentialActions{store: fakeCredentialStore{list: func() ([]string, error) {
		listCalls++
		return names, nil
	}}}

	assertReminders := func(a *App, want ...CredentialReminder) {
		t.Helper()
		got, err := a.ListCredentialReminders()
		if err != nil || got == nil || !slices.Equal(got, want) {
			t.Fatalf("listed %v, %v, want %v", got, err, want)
		}
	}
	assertReminders(app)
	if listCalls != 0 {
		t.Fatal("listing with no reminder storage queried credential labels")
	}
	if err := app.SaveCredentialReminder(CredentialReminder{Credential: "missing", ExpiresOn: "2032-02-29"}); err != errCredentialNotFound {
		t.Fatalf("absent label returned %v", err)
	}
	if err := app.SaveCredentialReminder(CredentialReminder{Credential: "alpha"}); err != nil {
		t.Fatalf("clear with no reminder returned %v", err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("empty listing or clear created storage: %v", err)
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	listCalls = 0
	assertReminders(app)
	if listCalls != 0 {
		t.Fatal("listing an empty file queried credential labels")
	}

	alpha := CredentialReminder{Credential: "alpha", RotateOn: "2032-02-29"}
	beta := CredentialReminder{Credential: "beta", ExpiresOn: "2032-02-29", RotateOn: "2032-02-01"}
	for _, reminder := range []CredentialReminder{beta, alpha} {
		if err := app.SaveCredentialReminder(reminder); err != nil {
			t.Fatal(err)
		}
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("reminder file was not private: %v, %v", info, err)
	}
	dirInfo, err := os.Stat(dir)
	if err != nil || dirInfo.Mode().Perm() != 0700 {
		t.Fatalf("reminder directory was not private: %v, %v", dirInfo, err)
	}
	fresh := newApp("unused", true)
	t.Cleanup(fresh.close)
	fresh.credentials = app.credentials
	assertReminders(fresh, alpha, beta)

	names = []string{"beta"}
	assertReminders(app, beta)
	beta.RotateOn = ""
	if err := app.SaveCredentialReminder(beta); err != nil {
		t.Fatal(err)
	}
	if err := app.SaveCredentialReminder(CredentialReminder{Credential: "alpha"}); err != errCredentialNotFound {
		t.Fatalf("clear for absent label returned %v", err)
	}
	names = []string{"alpha", "beta"}
	assertReminders(fresh, alpha, beta)
	for _, label := range names {
		if err := app.SaveCredentialReminder(CredentialReminder{Credential: label}); err != nil {
			t.Fatal(err)
		}
	}
	listCalls = 0
	assertReminders(fresh)
	if listCalls != 0 {
		t.Fatal("listing cleared reminders queried credential labels")
	}
}

func TestCredentialReminderRejectsUnsafeStorage(t *testing.T) {
	for _, fixture := range []string{"symlink directory", "public directory", "public file", "symlink file", "hard link", "oversized", "invalid JSON", "duplicate label", "unknown field", "symlink staging file"} {
		t.Run(fixture, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			dir := filepath.Join(home, ".purrmit")
			path := filepath.Join(dir, reminderFile)
			other := filepath.Join(home, "other")
			if fixture == "symlink directory" {
				if err := os.Mkdir(other, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(other, dir); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := os.Mkdir(dir, 0700); err != nil {
					t.Fatal(err)
				}
			}
			var err error
			switch fixture {
			case "public directory":
				err = os.Chmod(dir, 0755)
			case "public file":
				err = os.WriteFile(path, []byte("[]"), 0644)
			case "symlink file", "symlink staging file", "hard link":
				if err := os.WriteFile(other, []byte("[]"), 0600); err != nil {
					t.Fatal(err)
				}
				switch fixture {
				case "symlink file":
					err = os.Symlink(other, path)
				case "symlink staging file":
					err = os.Symlink(other, filepath.Join(dir, reminderPending))
				case "hard link":
					err = os.Link(other, path)
				}
			case "oversized":
				err = os.WriteFile(path, make([]byte, reminderMaxBytes+1), 0600)
			case "invalid JSON":
				err = os.WriteFile(path, []byte("[invalid]"), 0600)
			case "duplicate label":
				err = os.WriteFile(path, []byte(`[{"Credential":"alpha","ExpiresOn":"2032-02-29","RotateOn":""},{"Credential":"alpha","ExpiresOn":"2032-02-29","RotateOn":""}]`), 0600)
			case "unknown field":
				err = os.WriteFile(path, []byte(`[{"Credential":"alpha","ExpiresOn":"2032-02-29","RotateOn":"","Unknown":"fixture"}]`), 0600)
			}
			if err != nil {
				t.Fatal(err)
			}
			app := newApp("unused", true)
			t.Cleanup(app.close)
			app.credentials = &credentialActions{store: fakeCredentialStore{list: func() ([]string, error) {
				return []string{"alpha"}, nil
			}}}
			if _, err := app.ListCredentialReminders(); fixture != "symlink staging file" && err != errCredentialReminderLoad {
				t.Errorf("unsafe list returned %v", err)
			}
			if err := app.SaveCredentialReminder(CredentialReminder{Credential: "alpha", ExpiresOn: "2032-02-29"}); err != errCredentialReminderSave {
				t.Errorf("unsafe save returned %v", err)
			}
			if fixture == "symlink file" || fixture == "symlink staging file" || fixture == "hard link" {
				if data, err := os.ReadFile(other); err != nil || string(data) != "[]" {
					t.Errorf("linked fixture was modified: %v", err)
				}
			}
		})
	}
}

func TestConcurrentCredentialReminderSave(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	names := []string{"alpha", "beta", "gamma", "delta"}
	var wg sync.WaitGroup
	start := make(chan struct{})
	for _, name := range names {
		app := newApp("unused", true)
		t.Cleanup(app.close)
		app.credentials = &credentialActions{store: fakeCredentialStore{list: func() ([]string, error) {
			return names, nil
		}}}
		wg.Go(func() {
			<-start
			if err := app.SaveCredentialReminder(CredentialReminder{Credential: name, RotateOn: "2032-02-29"}); err != nil {
				t.Errorf("save %s: %v", name, err)
			}
		})
	}
	close(start)
	wg.Wait()

	got, err := loadCredentialReminders()
	if err != nil || len(got) != len(names) {
		t.Fatalf("concurrent saves left %v, %v", got, err)
	}
}
