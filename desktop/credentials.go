package main

import (
	"errors"
	"unicode/utf8"

	"github.com/optimm/Purrmit/internal/vault"
)

var (
	errCredentialName     = errors.New("Use 1 to 63 characters for the credential name. Start with a lowercase letter and use only lowercase letters, digits, hyphens, or underscores")
	errCredentialSecret   = errors.New("Enter a credential value of 1 to 4096 UTF-8 bytes")
	errCredentialEndpoint = errors.New("Use GET or HEAD and a public HTTPS URL with an explicit path, without a port, query, or fragment")
	errCredentialAPIToken = errors.New("Enter a bearer token of 8 to 2048 bytes without spaces")
	errCredentialExists   = errors.New("A credential with that name already exists")
	errCredentialNotFound = errors.New("That credential was not found")
	errCredentialList     = errors.New("Could not list credentials in the default macOS Keychain")
	errCredentialAdd      = errors.New("Could not add the credential to the default macOS Keychain")
	errCredentialRemove   = errors.New("Could not remove the credential from the default macOS Keychain")
)

type credentialStore interface {
	List() ([]string, error)
	Add(name string, secret []byte) error
	AddAPI(name, method, endpoint string, token []byte) error
	Remove(name string) error
}

type credentialActions struct {
	store credentialStore
	// The caller owns the returned buffer, including any bytes beyond its length.
	promptSecret  func(name string) ([]byte, error)
	confirmAPI    func(name, method, endpoint string) (bool, error)
	confirmRemove func(name string) (bool, error)
}

func (a *App) ListCredentials() ([]string, error) {
	a.vaultMu.Lock()
	defer a.vaultMu.Unlock()
	return a.listCredentialsLocked()
}

func (a *App) listCredentialsLocked() ([]string, error) {
	if a.credentials == nil || a.ctx.Err() != nil {
		return nil, errVaultUnavailable
	}
	names, err := a.credentials.store.List()
	if errors.Is(err, vault.ErrUnavailable) {
		return nil, errVaultUnavailable
	}
	if err != nil {
		return nil, errCredentialList
	}
	if names == nil {
		names = []string{}
	}
	return names, nil
}

func (a *App) AddCredential(name string) error {
	if !vault.ValidName(name) {
		return errCredentialName
	}
	return a.addCredential(name, "", "")
}

func (a *App) AddAPICredential(name, method, endpoint string) error {
	if !vault.ValidName(name) {
		return errCredentialName
	}
	if !vault.ValidEndpoint(method, endpoint) {
		return errCredentialEndpoint
	}
	return a.addCredential(name, method, endpoint)
}

func (a *App) addCredential(name, method, endpoint string) error {
	a.vaultMu.Lock()
	defer a.vaultMu.Unlock()
	if a.credentials == nil || a.ctx.Err() != nil {
		return errVaultUnavailable
	}
	secretError := errCredentialSecret
	if endpoint != "" {
		if a.credentials.confirmAPI == nil {
			return errVaultUnavailable
		}
		confirmed, err := a.credentials.confirmAPI(name, method, endpoint)
		if err != nil {
			return errVaultDialog
		}
		if !confirmed {
			return errVaultCanceled
		}
		if a.ctx.Err() != nil {
			return errVaultUnavailable
		}
		secretError = errCredentialAPIToken
	}
	secret, err := a.credentials.promptSecret(name)
	defer clear(secret[:cap(secret)])
	switch err {
	case nil:
	case errVaultCanceled:
		return err
	case errCredentialSecret:
		return secretError
	default:
		return errVaultDialog
	}
	if a.ctx.Err() != nil {
		return errVaultUnavailable
	}
	if len(secret) == 0 || len(secret) > vault.MaxBytes || !utf8.Valid(secret) {
		return secretError
	}
	if endpoint != "" {
		err = a.credentials.store.AddAPI(name, method, endpoint, secret)
		if errors.Is(err, vault.ErrInvalidSecret) {
			return secretError
		}
	} else {
		err = a.credentials.store.Add(name, secret)
	}
	switch {
	case err == nil:
		return nil
	case errors.Is(err, vault.ErrExists):
		return errCredentialExists
	case errors.Is(err, vault.ErrUnavailable):
		return errVaultUnavailable
	default:
		return errCredentialAdd
	}
}

func (a *App) RemoveCredential(name string) error {
	if !vault.ValidName(name) {
		return errCredentialName
	}
	a.vaultMu.Lock()
	defer a.vaultMu.Unlock()
	if a.credentials == nil || a.ctx.Err() != nil {
		return errVaultUnavailable
	}
	confirmed, err := a.credentials.confirmRemove(name)
	if err != nil {
		return errVaultDialog
	}
	if !confirmed {
		return errVaultCanceled
	}
	if a.ctx.Err() != nil {
		return errVaultUnavailable
	}
	err = a.credentials.store.Remove(name)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, vault.ErrNotFound):
		return errCredentialNotFound
	case errors.Is(err, vault.ErrUnavailable):
		return errVaultUnavailable
	default:
		return errCredentialRemove
	}
}
