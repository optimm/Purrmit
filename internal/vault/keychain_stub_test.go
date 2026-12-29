//go:build !darwin || !cgo

package vault

import "testing"

func TestStoreUnavailable(t *testing.T) {
	store := Store{}
	if err := store.Add("valid", make([]byte, MaxBytes)); err != ErrUnavailable {
		t.Errorf("Add without Keychain: %v", err)
	}
	if names, err := store.List(); names != nil || err != ErrUnavailable {
		t.Errorf("List without Keychain: %v, %v", names, err)
	}
	if err := store.Remove("valid"); err != ErrUnavailable {
		t.Errorf("Remove without Keychain: %v", err)
	}
	if reader, err := store.OpenModelReader("valid"); reader != nil || err != ErrUnavailable {
		t.Errorf("OpenModelReader without Keychain: %v, %v", reader, err)
	}
}
