// Package vault manages named secrets in the local system Keychain.
package vault

import (
	"errors"
	"regexp"
	"slices"
)

const maxNameBytes = 63

// MaxBytes is the maximum number of bytes in a secret.
const MaxBytes = 4096

var (
	ErrInvalidName   = errors.New("invalid vault name")
	ErrInvalidSecret = errors.New("invalid vault secret length")
	ErrExists        = errors.New("vault name already exists")
	ErrNotFound      = errors.New("vault entry not found")
	ErrUnavailable   = errors.New("vault unavailable")
)

var namePattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,62}$`)

type entryKind uint8

const (
	secretEntry entryKind = iota
	apiEntry
)

// ValidName reports whether name can be used as a vault account.
func ValidName(name string) bool {
	return len(name) <= maxNameBytes && namePattern.MatchString(name)
}

// Store uses the default system Keychain. Its zero value is ready to use.
type Store struct{}

// Add creates a vault entry. The caller retains ownership of secret.
func (Store) Add(name string, secret []byte) error {
	if !ValidName(name) {
		return ErrInvalidName
	}
	if len(secret) == 0 || len(secret) > MaxBytes {
		return ErrInvalidSecret
	}
	return addKeychain(name, secret, secretEntry)
}

// List returns the sorted names of managed vault entries.
func (Store) List() ([]string, error) {
	names, err := listKeychain()
	if err != nil {
		return nil, err
	}
	slices.Sort(names)
	return names, nil
}

// Remove deletes a managed vault entry.
func (Store) Remove(name string) error {
	if !ValidName(name) {
		return ErrInvalidName
	}
	return removeKeychain(name)
}
