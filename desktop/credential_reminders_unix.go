//go:build (darwin && !ios) || (linux && !android)

package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/optimm/Purrmit/internal/vault"
	"golang.org/x/sys/unix"
)

const (
	reminderFile       = "reminders.json"
	reminderPending    = ".reminders.pending"
	reminderMaxBytes   = 64 << 10
	reminderDirFlags   = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC
	reminderLockWindow = 100 * time.Millisecond
)

var errReminderStorage = errors.New("credential reminder storage unavailable")

func loadCredentialReminders() ([]CredentialReminder, error) {
	dir, err := openReminderDirectory(false, unix.LOCK_SH)
	if errors.Is(err, unix.ENOENT) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer unix.Close(dir)
	return readCredentialReminders(dir)
}

func storeCredentialReminder(reminder CredentialReminder) error {
	dir, err := openReminderDirectory(!reminder.empty(), unix.LOCK_EX)
	if errors.Is(err, unix.ENOENT) && reminder.empty() {
		return nil
	}
	if err != nil {
		return err
	}
	defer unix.Close(dir)
	reminders, err := readCredentialReminders(dir)
	if err != nil {
		return err
	}
	index, exists := slices.BinarySearchFunc(reminders, reminder.Credential, func(entry CredentialReminder, name string) int {
		return cmp.Compare(entry.Credential, name)
	})
	switch {
	case !exists && reminder.empty():
		return nil
	case !exists:
		reminders = slices.Insert(reminders, index, reminder)
	case reminder.empty():
		reminders = slices.Delete(reminders, index, index+1)
	case reminders[index] == reminder:
		return nil
	default:
		reminders[index] = reminder
	}
	return writeCredentialReminders(dir, reminders)
}

func openReminderDirectory(create bool, lock int) (int, error) {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return -1, errReminderStorage
	}
	homeFD, err := unix.Open(filepath.Clean(home), reminderDirFlags, 0)
	if err != nil {
		return -1, errReminderStorage
	}
	defer unix.Close(homeFD)
	var stat unix.Stat_t
	if err := unix.Fstat(homeFD, &stat); err != nil || stat.Uid != uint32(os.Geteuid()) || stat.Mode&0022 != 0 {
		return -1, errReminderStorage
	}
	if create {
		err := unix.Mkdirat(homeFD, ".purrmit", 0700)
		if err == nil {
			if err := unix.Fsync(homeFD); err != nil {
				return -1, errReminderStorage
			}
		} else if !errors.Is(err, unix.EEXIST) {
			return -1, errReminderStorage
		}
	}
	dir, err := unix.Openat(homeFD, ".purrmit", reminderDirFlags, 0)
	if err != nil {
		return -1, err
	}
	if err := unix.Fstat(dir, &stat); err != nil || stat.Uid != uint32(os.Geteuid()) || stat.Mode&07777 != 0700 {
		unix.Close(dir)
		return -1, errReminderStorage
	}
	// Lock the directory so atomic replacement of the data file preserves serialization.
	deadline := time.Now().Add(reminderLockWindow)
	for {
		err := unix.Flock(dir, lock|unix.LOCK_NB)
		if err == nil {
			return dir, nil
		}
		if !errors.Is(err, unix.EWOULDBLOCK) || !time.Now().Before(deadline) {
			unix.Close(dir)
			return -1, errReminderStorage
		}
		time.Sleep(time.Millisecond)
	}
}

func privateReminderFile(stat *unix.Stat_t) bool {
	return stat.Uid == uint32(os.Geteuid()) && stat.Mode&(unix.S_IFMT|07777) == unix.S_IFREG|0600 && stat.Nlink == 1
}

func readCredentialReminders(dir int) ([]CredentialReminder, error) {
	fd, err := unix.Openat(dir, reminderFile, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ENOENT) {
		return nil, nil
	}
	if err != nil {
		return nil, errReminderStorage
	}
	file := os.NewFile(uintptr(fd), reminderFile)
	defer file.Close()

	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil || !privateReminderFile(&stat) || stat.Size > reminderMaxBytes {
		return nil, errReminderStorage
	}
	data, err := io.ReadAll(io.LimitReader(file, reminderMaxBytes+1))
	if err != nil || len(data) > reminderMaxBytes {
		return nil, errReminderStorage
	}
	if len(data) == 0 {
		return nil, nil
	}

	var reminders []CredentialReminder
	if err := json.Unmarshal(data, &reminders); err != nil || reminders == nil {
		return nil, errReminderStorage
	}
	last := ""
	for _, reminder := range reminders {
		if !vault.ValidName(reminder.Credential) || reminder.Credential <= last || reminder.empty() ||
			!validReminderDate(reminder.ExpiresOn) || !validReminderDate(reminder.RotateOn) {
			return nil, errReminderStorage
		}
		last = reminder.Credential
	}

	// Match the stored schema, including field casing and uniqueness.
	var compact bytes.Buffer
	if err := json.Compact(&compact, data); err != nil {
		return nil, errReminderStorage
	}
	canonical, err := json.Marshal(reminders)
	if err != nil || !bytes.Equal(compact.Bytes(), canonical) {
		return nil, errReminderStorage
	}
	return reminders, nil
}

func writeCredentialReminders(dir int, reminders []CredentialReminder) error {
	data, err := json.Marshal(reminders)
	if err != nil || len(data)+1 > reminderMaxBytes {
		return errReminderStorage
	}
	// Recover a staging file left by an interrupted writer.
	var stat unix.Stat_t
	err = unix.Fstatat(dir, reminderPending, &stat, unix.AT_SYMLINK_NOFOLLOW)
	if err == nil {
		if !privateReminderFile(&stat) || unix.Unlinkat(dir, reminderPending, 0) != nil {
			return errReminderStorage
		}
	} else if !errors.Is(err, unix.ENOENT) {
		return errReminderStorage
	}

	fd, err := unix.Openat(dir, reminderPending, unix.O_CREAT|unix.O_EXCL|unix.O_WRONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return errReminderStorage
	}
	defer unix.Unlinkat(dir, reminderPending, 0)
	file := os.NewFile(uintptr(fd), reminderPending)
	writeErr := writeReminderFile(file, append(data, '\n'))
	closeErr := file.Close()
	if writeErr != nil || closeErr != nil {
		return errReminderStorage
	}
	if err := unix.Renameat(dir, reminderPending, dir, reminderFile); err != nil {
		return errReminderStorage
	}
	return unix.Fsync(dir)
}

func writeReminderFile(file *os.File, data []byte) error {
	if err := file.Chmod(0600); err != nil {
		return err
	}
	if _, err := file.Write(data); err != nil {
		return err
	}
	return file.Sync()
}
