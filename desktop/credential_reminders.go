package main

import (
	"errors"
	"slices"
	"time"

	"github.com/optimm/Purrmit/internal/vault"
)

var (
	errCredentialReminderDate = errors.New("Enter a valid date in YYYY-MM-DD format")
	errCredentialReminderLoad = errors.New("Could not load credential reminders")
	errCredentialReminderSave = errors.New("Could not save the credential reminder")
)

// CredentialReminder holds optional local calendar dates for a vault label.
type CredentialReminder struct {
	Credential string
	ExpiresOn  string
	RotateOn   string
}

func (a *App) ListCredentialReminders() ([]CredentialReminder, error) {
	a.vaultMu.Lock()
	defer a.vaultMu.Unlock()

	reminders, err := loadCredentialReminders()
	if err != nil {
		return nil, errCredentialReminderLoad
	}
	if len(reminders) == 0 {
		return []CredentialReminder{}, nil
	}
	names, err := a.listCredentialsLocked()
	if err != nil {
		return nil, err
	}
	if a.ctx.Err() != nil {
		return nil, errVaultUnavailable
	}

	saved := make(map[string]struct{}, len(names))
	for _, name := range names {
		saved[name] = struct{}{}
	}
	return slices.DeleteFunc(reminders, func(reminder CredentialReminder) bool {
		_, ok := saved[reminder.Credential]
		return !ok
	}), nil
}

func (a *App) SaveCredentialReminder(reminder CredentialReminder) error {
	if !vault.ValidName(reminder.Credential) {
		return errCredentialName
	}
	if !validReminderDate(reminder.ExpiresOn) || !validReminderDate(reminder.RotateOn) {
		return errCredentialReminderDate
	}
	a.vaultMu.Lock()
	defer a.vaultMu.Unlock()

	names, err := a.listCredentialsLocked()
	if err != nil {
		return err
	}
	if a.ctx.Err() != nil {
		return errVaultUnavailable
	}
	if !slices.Contains(names, reminder.Credential) {
		return errCredentialNotFound
	}
	if err := storeCredentialReminder(reminder); err != nil {
		return errCredentialReminderSave
	}
	return nil
}

func validReminderDate(value string) bool {
	if value == "" {
		return true
	}
	if len(value) != len(time.DateOnly) {
		return false
	}
	date, err := time.Parse(time.DateOnly, value)
	return err == nil && date.Year() > 0 && date.Format(time.DateOnly) == value
}

func (r CredentialReminder) empty() bool {
	return r.ExpiresOn == "" && r.RotateOn == ""
}
