package main

import (
	"errors"
	"strconv"
)

var (
	errVaultAppID       = errors.New("Enter a positive GitHub App ID in decimal without leading zeros")
	errVaultUnavailable = errors.New("Keychain actions are unavailable")
	errVaultDialog      = errors.New("Could not open the native Keychain action dialog")
	errVaultCanceled    = errors.New("Keychain action canceled")
	errVaultFile        = errors.New("Choose a regular signing key file no larger than 16 KiB")
	errVaultAdd         = errors.New("Could not add the signing key to the default macOS Keychain. The file must contain a valid key and there must be no existing key for this GitHub App")
	errVaultVerify      = errors.New("Could not verify a usable signing key for this GitHub App in the default macOS Keychain")
	errVaultRemove      = errors.New("Could not remove a desktop-managed key for this GitHub App from the default macOS Keychain")
)

type vaultActions struct {
	chooseFile func(title string) (string, error)
	confirm    func(title, message, action string) (bool, error)
	readKey    func(path string) ([]byte, error)
	add        func(appID int64, data []byte) error
	verify     func(appID int64) error
	remove     func(appID int64) error
}

func vaultAppID(id string) (int64, error) {
	if len(id) == 0 || len(id) > 19 || id[0] < '1' || id[0] > '9' {
		return 0, errVaultAppID
	}
	appID, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return 0, errVaultAppID
	}
	return appID, nil
}

func (a *App) AddAppKey(id string) error {
	appID, err := vaultAppID(id)
	if err != nil {
		return err
	}
	a.vaultMu.Lock()
	defer a.vaultMu.Unlock()
	if a.vault == nil || a.ctx.Err() != nil {
		return errVaultUnavailable
	}
	title := "Add signing key for GitHub App " + id
	path, err := a.vault.chooseFile(title)
	if err != nil {
		return errVaultDialog
	}
	if path == "" {
		return errVaultCanceled
	}
	if err := a.confirmVaultAction(title, "Save the selected file as the signing key for this App in the default macOS Keychain?", "Add Key"); err != nil {
		return err
	}
	data, err := a.vault.readKey(path)
	defer clear(data)
	if err != nil {
		return errVaultFile
	}
	if err := a.vault.add(appID, data); err != nil {
		return errVaultAdd
	}
	return nil
}

func (a *App) VerifyAppKey(id string) error {
	appID, err := vaultAppID(id)
	if err != nil {
		return err
	}
	a.vaultMu.Lock()
	defer a.vaultMu.Unlock()
	if a.vault == nil || a.ctx.Err() != nil {
		return errVaultUnavailable
	}
	if err := a.vault.verify(appID); err != nil {
		return errVaultVerify
	}
	return nil
}

func (a *App) RemoveAppKey(id string) error {
	appID, err := vaultAppID(id)
	if err != nil {
		return err
	}
	a.vaultMu.Lock()
	defer a.vaultMu.Unlock()
	if a.vault == nil || a.ctx.Err() != nil {
		return errVaultUnavailable
	}
	if err := a.confirmVaultAction("Remove signing key for GitHub App "+id+"?",
		"Remove the desktop-managed key from the default macOS Keychain. Brokers configured for this App may fail when they next need to sign in.", "Remove Key"); err != nil {
		return err
	}
	if err := a.vault.remove(appID); err != nil {
		return errVaultRemove
	}
	return nil
}

// confirmVaultAction runs under vaultMu.
func (a *App) confirmVaultAction(title, message, action string) error {
	if a.ctx.Err() != nil {
		return errVaultUnavailable
	}
	confirmed, err := a.vault.confirm(title, message, action)
	if err != nil {
		return errVaultDialog
	}
	if !confirmed {
		return errVaultCanceled
	}
	if a.ctx.Err() != nil {
		return errVaultUnavailable
	}
	return nil
}
