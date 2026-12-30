//go:build (!darwin || ios) && (!linux || android)

package main

func loadCredentialReminders() ([]CredentialReminder, error) {
	return nil, errCredentialReminderLoad
}

func storeCredentialReminder(CredentialReminder) error {
	return errCredentialReminderSave
}
