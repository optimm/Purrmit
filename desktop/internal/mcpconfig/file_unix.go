//go:build (darwin && !ios) || (linux && !android)

package mcpconfig

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

const directoryFlags = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC

type configSnapshot struct {
	data   []byte
	stat   unix.Stat_t
	exists bool
}

func ensureDefaultCodexDir(home string) error {
	dir, err := openDirectory(home)
	if err != nil {
		return err
	}
	defer unix.Close(dir)
	if err := unix.Mkdirat(dir, ".codex", 0700); err != nil && !errors.Is(err, unix.EEXIST) {
		return ErrUnavailable
	}
	child, err := unix.Openat(dir, ".codex", directoryFlags, 0)
	if err != nil {
		return ErrUnavailable
	}
	unix.Close(child)
	return nil
}

func updateConfig(path string, merge func([]byte, bool) ([]byte, error)) (bool, error) {
	parent, name := filepath.Dir(path), filepath.Base(path)
	dir, err := openDirectory(parent)
	if err != nil {
		return false, err
	}
	defer unix.Close(dir)
	// Serialize installations using the same directory without creating a lock file.
	if err := unix.Flock(dir, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		if errors.Is(err, unix.EWOULDBLOCK) {
			return false, ErrConflict
		}
		return false, ErrUnavailable
	}

	before, err := readConfig(dir, name)
	if err != nil {
		return false, err
	}
	next, err := merge(before.data, before.exists)
	if err != nil {
		return false, err
	}
	if len(next) > maxConfigBytes {
		return false, ErrUnavailable
	}
	if next == nil {
		return false, verifyDestination(dir, parent, name, before)
	}
	temp, staged, err := stageConfig(dir, next)
	if err != nil {
		return false, err
	}
	defer func() {
		var current unix.Stat_t
		if unix.Fstatat(dir, temp, &current, unix.AT_SYMLINK_NOFOLLOW) == nil &&
			current.Dev == staged.Dev && current.Ino == staged.Ino {
			unix.Unlinkat(dir, temp, 0)
		}
	}()

	if err := verifyDestination(dir, parent, name, before); err != nil {
		return false, err
	}
	var currentStage unix.Stat_t
	if unix.Fstatat(dir, temp, &currentStage, unix.AT_SYMLINK_NOFOLLOW) != nil ||
		!sameRevision(staged, currentStage) {
		return false, ErrConflict
	}
	if before.exists {
		err = unix.Renameat(dir, temp, dir, name)
	} else {
		// Publishing through a hard link cannot replace a newly created destination.
		err = unix.Linkat(dir, temp, dir, name, 0)
	}
	if errors.Is(err, unix.EEXIST) {
		return false, ErrConflict
	}
	if err != nil {
		return false, ErrUnavailable
	}
	return true, nil
}

func readConfigPath(path string) ([]byte, bool, error) {
	dir, err := walkDirectory(filepath.Dir(path))
	if errors.Is(err, unix.ENOENT) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, ErrUnavailable
	}
	defer unix.Close(dir)
	snapshot, err := readConfig(dir, filepath.Base(path))
	return snapshot.data, snapshot.exists, err
}

func openDirectory(path string) (int, error) {
	dir, err := walkDirectory(path)
	if err != nil {
		return -1, ErrUnavailable
	}
	return dir, nil
}

func walkDirectory(path string) (int, error) {
	dir, err := unix.Open("/", directoryFlags, 0)
	if err != nil {
		return -1, err
	}
	if path == "/" {
		return dir, nil
	}
	for part := range strings.SplitSeq(strings.TrimPrefix(path, "/"), "/") {
		next, err := unix.Openat(dir, part, directoryFlags, 0)
		unix.Close(dir)
		if err != nil {
			return -1, err
		}
		dir = next
	}
	return dir, nil
}

func readConfig(dir int, name string) (configSnapshot, error) {
	var before unix.Stat_t
	err := unix.Fstatat(dir, name, &before, unix.AT_SYMLINK_NOFOLLOW)
	if errors.Is(err, unix.ENOENT) {
		return configSnapshot{}, nil
	}
	if err != nil || before.Mode&unix.S_IFMT != unix.S_IFREG || before.Size > maxConfigBytes {
		return configSnapshot{}, ErrUnavailable
	}
	fd, err := unix.Openat(dir, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return configSnapshot{}, ErrUnavailable
	}
	file := os.NewFile(uintptr(fd), "MCP config")
	defer file.Close()
	var after unix.Stat_t
	if unix.Fstat(fd, &after) != nil {
		return configSnapshot{}, ErrUnavailable
	}
	if !sameRevision(before, after) {
		return configSnapshot{}, ErrConflict
	}
	data, err := readBounded(file)
	if err != nil {
		return configSnapshot{}, err
	}
	if unix.Fstat(fd, &after) != nil {
		return configSnapshot{}, ErrUnavailable
	}
	if !sameRevision(before, after) || int64(len(data)) != after.Size {
		return configSnapshot{}, ErrConflict
	}
	var named unix.Stat_t
	if unix.Fstatat(dir, name, &named, unix.AT_SYMLINK_NOFOLLOW) != nil || !sameRevision(after, named) {
		return configSnapshot{}, ErrConflict
	}
	return configSnapshot{data: data, stat: after, exists: true}, nil
}

func sameRevision(before, after unix.Stat_t) bool {
	return before.Dev == after.Dev && before.Ino == after.Ino &&
		before.Mode == after.Mode && before.Size == after.Size &&
		before.Mtim == after.Mtim && before.Ctim == after.Ctim
}

func verifyDestination(dir int, parent, name string, before configSnapshot) error {
	reopened, err := openDirectory(parent)
	if err != nil {
		return err
	}
	defer unix.Close(reopened)
	var oldDirectory, newDirectory unix.Stat_t
	if unix.Fstat(dir, &oldDirectory) != nil || unix.Fstat(reopened, &newDirectory) != nil {
		return ErrUnavailable
	}
	if oldDirectory.Dev != newDirectory.Dev || oldDirectory.Ino != newDirectory.Ino {
		return ErrConflict
	}
	current, err := readConfig(dir, name)
	if err != nil {
		return err
	}
	if current.exists != before.exists || !sameRevision(before.stat, current.stat) ||
		!bytes.Equal(before.data, current.data) {
		return ErrConflict
	}
	return nil
}

func stageConfig(dir int, data []byte) (string, unix.Stat_t, error) {
	var stat unix.Stat_t
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", stat, ErrUnavailable
	}
	name := ".purrmit-mcp-" + hex.EncodeToString(random[:])
	fd, err := unix.Openat(dir, name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return "", stat, ErrUnavailable
	}
	file := os.NewFile(uintptr(fd), "MCP config staging file")
	err = file.Chmod(0600)
	if err == nil {
		_, err = file.Write(data)
	}
	if err == nil {
		err = file.Sync()
	}
	if err == nil {
		err = unix.Fstat(fd, &stat)
	}
	closeErr := file.Close()
	if err != nil || closeErr != nil {
		unix.Unlinkat(dir, name, 0)
		return "", stat, ErrUnavailable
	}
	return name, stat, nil
}
