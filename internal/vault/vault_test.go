package vault

import (
	"strings"
	"testing"
)

func TestValidName(t *testing.T) {
	for _, name := range []string{"a", "api_token-1", strings.Repeat("a", 63)} {
		if !ValidName(name) {
			t.Errorf("ValidName(%q) = false", name)
		}
	}
	for _, name := range []string{
		"", "1key", "-key", "_key", "Key", "foo/bar", "a.b", "two keys",
		"key\x00", "key\n", "é", strings.Repeat("a", 64),
	} {
		if ValidName(name) {
			t.Errorf("ValidName(%q) = true", name)
		}
	}
}

func TestStoreRejectsInvalidInput(t *testing.T) {
	store := Store{}
	if err := store.Add("INVALID", []byte{1}); err != ErrInvalidName {
		t.Errorf("Add with invalid name: %v", err)
	}
	if err := store.Remove("INVALID"); err != ErrInvalidName {
		t.Errorf("Remove with invalid name: %v", err)
	}
	if reader, err := store.OpenModelReader("INVALID"); reader != nil || err != ErrInvalidName {
		t.Errorf("OpenModelReader with invalid name: %v, %v", reader, err)
	}
	if err := store.Add("valid", nil); err != ErrInvalidSecret {
		t.Errorf("Add with empty secret: %v", err)
	}
	if err := store.Add("valid", make([]byte, MaxBytes+1)); err != ErrInvalidSecret {
		t.Errorf("Add with oversized secret: %v", err)
	}
}
