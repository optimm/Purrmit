package sqlite

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
)

const connectionOptions = "mode=rw&_busy_timeout=0&_locking_mode=EXCLUSIVE&_synchronous=EXTRA&_txlock=exclusive"

func databasePath(path string) (string, error) {
	if path == "" {
		return "", errors.New("ledger path is empty")
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	// Resolve directory aliases such as macOS /var before passing a path to
	// SQLite. The database and sidecars themselves must be regular files.
	directory, err := filepath.EvalSymlinks(filepath.Dir(absolute))
	if err != nil {
		return "", err
	}
	return filepath.Join(directory, filepath.Base(absolute)), nil
}

func databaseURI(path string) string {
	return (&url.URL{Scheme: "file", Path: filepath.ToSlash(path), RawQuery: connectionOptions}).String()
}

func prepareDatabase(path string, createOnly, existingOnly bool) (os.FileInfo, bool, error) {
	info, err := os.Lstat(path)
	if err == nil {
		if createOnly {
			return nil, false, &os.PathError{Op: "create", Path: path, Err: os.ErrExist}
		}
		if err := verifyFile(info); err != nil {
			return nil, false, err
		}
		return info, false, verifySidecars(path, true)
	}
	if existingOnly || !errors.Is(err, os.ErrNotExist) {
		return nil, false, err
	}
	if err := verifySidecars(path, false); err != nil {
		return nil, false, err
	}
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return nil, false, err
	}
	info, statErr := file.Stat()
	if err := errors.Join(statErr, file.Close()); err != nil {
		return nil, true, err
	}
	return info, true, verifyFile(info)
}

func verifyDatabase(path string, original os.FileInfo) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !os.SameFile(original, info) {
		return errors.New("ledger database file changed")
	}
	if err := verifyFile(info); err != nil {
		return err
	}
	return verifySidecars(path, true)
}

func verifySidecars(path string, allowJournal bool) error {
	for _, suffix := range []string{"-journal", "-wal", "-shm"} {
		info, err := os.Lstat(path + suffix)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if suffix != "-journal" || !allowJournal {
			return fmt.Errorf("unexpected SQLite sidecar %s", suffix)
		}
		if err := verifyFile(info); err != nil {
			return fmt.Errorf("ledger rollback journal: %w", err)
		}
	}
	return nil
}

func verifyFile(info os.FileInfo) error {
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || !ownedFile(info) {
		return errors.New("ledger file must be a regular single-link file owned by the broker user with mode 0600")
	}
	return nil
}
