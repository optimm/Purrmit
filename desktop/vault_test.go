package main

import (
	"bytes"
	"errors"
	"math"
	"strings"
	"testing"
)

func TestVaultAppID(t *testing.T) {
	app := newApp("unused", true)
	t.Cleanup(app.close)
	for _, id := range []string{"", "0", "001", "+1", "-1", " 1", "1\n", "1_000", "1e2", "١", "9223372036854775808"} {
		for _, action := range []func(string) error{app.AddAppKey, app.VerifyAppKey, app.RemoveAppKey} {
			if err := action(id); err != errVaultAppID {
				t.Errorf("ID %q returned %v", id, err)
			}
		}
	}
	if got, err := vaultAppID("9223372036854775807"); got != math.MaxInt64 || err != nil {
		t.Fatalf("maximum ID returned %v, %v", got, err)
	}
	if err := app.VerifyAppKey("1"); err != errVaultUnavailable {
		t.Fatalf("verification without native setup returned %v", err)
	}
}

func TestVaultAdd(t *testing.T) {
	app := newApp("unused", true)
	t.Cleanup(app.close)
	const (
		id   = "9007199254740993"
		path = "/sensitive/path"
	)
	privateErr := errors.New(path)
	var data []byte
	var backendErr error
	var backendCalled bool
	app.vault = &vaultActions{
		chooseFile: func(title string) (string, error) {
			if !strings.Contains(title, id) {
				t.Errorf("chooser title %q omits App ID", title)
			}
			return path, nil
		},
		confirm: func(title, message, action string) (bool, error) {
			if !strings.Contains(title, id) || !strings.Contains(message, "Keychain") || action != "Add Key" {
				t.Errorf("unexpected import prompt %q, %q, %q", title, message, action)
			}
			return true, nil
		},
		readKey: func(selected string) ([]byte, error) {
			if selected != path {
				t.Fatalf("reading unexpected file %q", selected)
			}
			data = []byte("key bytes")
			return data, nil
		},
		add: func(got int64, key []byte) error {
			backendCalled = true
			if got != 9007199254740993 || string(key) != "key bytes" {
				t.Error("adding unexpected App ID or key")
			}
			return backendErr
		},
	}
	for _, want := range []error{nil, errVaultAdd} {
		backendCalled = false
		if want != nil {
			backendErr = privateErr
		}
		if err := app.AddAppKey(id); err != want || !backendCalled {
			t.Errorf("AddAppKey returned %v, want %v after touching backend", err, want)
		}
		if !bytes.Equal(data, make([]byte, len(data))) {
			t.Error("key buffer survived import")
		}
	}
	if app.selected != "" || app.owned != nil {
		t.Fatal("Vault operation selected a workspace")
	}
}

func TestVaultDialogCancellationAndErrors(t *testing.T) {
	app := newApp("unused", true)
	t.Cleanup(app.close)
	privateErr := errors.New("private path and key data")
	app.vault = &vaultActions{
		chooseFile: func(string) (string, error) { return "", nil },
		confirm:    func(string, string, string) (bool, error) { return false, nil },
		verify:     func(int64) error { return privateErr },
	}
	if err := app.AddAppKey("1"); err != errVaultCanceled {
		t.Errorf("chooser cancel returned %v", err)
	}
	if err := app.RemoveAppKey("1"); err != errVaultCanceled {
		t.Errorf("removal cancel returned %v", err)
	}
	if err := app.VerifyAppKey("1"); err != errVaultVerify {
		t.Errorf("verify failure returned %v", err)
	}
	app.vault.chooseFile = func(string) (string, error) { return "", privateErr }
	if err := app.AddAppKey("1"); err != errVaultDialog {
		t.Errorf("chooser failure returned %v", err)
	}
	app.vault.chooseFile = func(string) (string, error) { return "/private", nil }
	if err := app.AddAppKey("1"); err != errVaultCanceled {
		t.Errorf("import confirmation cancel returned %v", err)
	}
	app.vault.confirm = func(string, string, string) (bool, error) { return true, privateErr }
	if err := app.RemoveAppKey("1"); err != errVaultDialog {
		t.Errorf("confirmation failure returned %v", err)
	}
	data := []byte("partial read")
	app.vault.readKey = func(string) ([]byte, error) { return data, privateErr }
	app.vault.confirm = func(string, string, string) (bool, error) { return true, nil }
	if err := app.AddAppKey("1"); err != errVaultFile || !bytes.Equal(data, make([]byte, len(data))) {
		t.Errorf("read failure returned %v, or left key data", err)
	}
	app.vault.confirm = func(title, message, action string) (bool, error) {
		if !strings.Contains(title, "App 1?") || !strings.Contains(message, "Brokers") || action != "Remove Key" {
			t.Errorf("unexpected removal prompt %q, %q, %q", title, message, action)
		}
		return true, nil
	}
	app.vault.remove = func(appID int64) error {
		if appID != 1 {
			t.Errorf("unexpected removal target %d", appID)
		}
		return privateErr
	}
	if err := app.RemoveAppKey("1"); err != errVaultRemove {
		t.Errorf("removal failure returned %v", err)
	}
	app.vault.remove = func(int64) error { return nil }
	if err := app.RemoveAppKey("1"); err != nil {
		t.Errorf("confirmed removal returned %v", err)
	}
}
