//go:build (darwin && !ios) || (linux && !android)

package credentialpolicy

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

const (
	policyDirectory = "credential-policies"
	fileSuffix      = ".json"
	pendingFile     = ".pending"
	maxBytes        = 1024
	directoryFlags  = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC
)

var errAbsent = errors.New("credential policy storage absent")

func (s store) load(name string) (*Policy, error) {
	dir, err := s.open(false, unix.LOCK_SH)
	if err == errAbsent {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer unix.Close(dir)
	return readPolicy(dir, name)
}

func (s store) save(p Policy) error {
	dir, err := s.open(true, unix.LOCK_EX)
	if err != nil {
		return err
	}
	defer unix.Close(dir)
	if _, err := readPolicy(dir, p.Credential); err != nil {
		return err
	}
	// A process interrupted before publishing may have left the staging file.
	if err := clearPending(dir); err != nil {
		return err
	}
	fd, err := unix.Openat(dir, pendingFile, unix.O_CREAT|unix.O_EXCL|unix.O_WRONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return ErrUnavailable
	}
	defer unix.Unlinkat(dir, pendingFile, 0)
	file := os.NewFile(uintptr(fd), pendingFile)
	writeErr := writePolicy(file, p)
	closeErr := file.Close()
	if writeErr != nil || closeErr != nil {
		return ErrUnavailable
	}
	if err := unix.Renameat(dir, pendingFile, dir, p.Credential+fileSuffix); err != nil {
		return ErrUnavailable
	}
	return syncDirectory(dir)
}

func (s store) remove(name string) error {
	dir, err := s.open(false, unix.LOCK_EX)
	if err == errAbsent {
		return nil
	}
	if err != nil {
		return err
	}
	defer unix.Close(dir)
	policy, err := readPolicy(dir, name)
	if err != nil || policy == nil {
		return err
	}
	if err := unix.Unlinkat(dir, name+fileSuffix, 0); err != nil {
		return ErrUnavailable
	}
	return syncDirectory(dir)
}

func (s store) open(create bool, lock int) (int, error) {
	if !filepath.IsAbs(s.home) {
		return -1, ErrUnavailable
	}
	home, err := unix.Open(filepath.Clean(s.home), directoryFlags, 0)
	if err != nil {
		return -1, ErrUnavailable
	}
	defer unix.Close(home)
	var stat unix.Stat_t
	if err := unix.Fstat(home, &stat); err != nil || stat.Uid != uint32(os.Getuid()) || stat.Mode&0022 != 0 {
		return -1, ErrUnavailable
	}
	root, err := openPrivateDirectory(home, ".purrmit", create)
	if err != nil {
		return -1, err
	}
	defer unix.Close(root)
	dir, err := openPrivateDirectory(root, policyDirectory, create)
	if err != nil {
		return -1, err
	}
	deadline := time.Now().Add(25 * time.Millisecond)
	for {
		err := unix.Flock(dir, lock|unix.LOCK_NB)
		if err == nil {
			return dir, nil
		}
		if !errors.Is(err, unix.EWOULDBLOCK) || !time.Now().Before(deadline) {
			unix.Close(dir)
			return -1, ErrUnavailable
		}
		time.Sleep(time.Millisecond)
	}
}

func openPrivateDirectory(parent int, name string, create bool) (int, error) {
	if create {
		err := unix.Mkdirat(parent, name, 0700)
		if err == nil {
			if err := syncDirectory(parent); err != nil {
				return -1, err
			}
		} else if !errors.Is(err, unix.EEXIST) {
			return -1, ErrUnavailable
		}
	}
	fd, err := unix.Openat(parent, name, directoryFlags, 0)
	if errors.Is(err, unix.ENOENT) && !create {
		return -1, errAbsent
	}
	if err != nil {
		return -1, ErrUnavailable
	}
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil || stat.Uid != uint32(os.Getuid()) || stat.Mode&07777 != 0700 {
		unix.Close(fd)
		return -1, ErrUnavailable
	}
	return fd, nil
}

func clearPending(dir int) error {
	var stat unix.Stat_t
	err := unix.Fstatat(dir, pendingFile, &stat, unix.AT_SYMLINK_NOFOLLOW)
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	if err != nil || !privateFile(&stat) {
		return ErrUnavailable
	}
	if err := unix.Unlinkat(dir, pendingFile, 0); err != nil {
		return ErrUnavailable
	}
	return nil
}

func privateFile(stat *unix.Stat_t) bool {
	return stat.Uid == uint32(os.Getuid()) && stat.Mode&(unix.S_IFMT|07777) == unix.S_IFREG|0600 && stat.Nlink == 1
}

func writePolicy(file *os.File, p Policy) error {
	if err := file.Chmod(0600); err != nil {
		return err
	}
	if err := json.NewEncoder(file).Encode(p); err != nil {
		return err
	}
	return file.Sync()
}

func readPolicy(dir int, name string) (*Policy, error) {
	fd, err := unix.Openat(dir, name+fileSuffix, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ENOENT) {
		return nil, nil
	}
	if err != nil {
		return nil, ErrUnavailable
	}
	file := os.NewFile(uintptr(fd), "credential policy")
	defer file.Close()
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil || !privateFile(&stat) || stat.Size > maxBytes {
		return nil, ErrUnavailable
	}
	data, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil || len(data) > maxBytes {
		return nil, ErrUnavailable
	}
	var p Policy
	if err := json.Unmarshal(data, &p); err != nil || p.Credential != name || Validate(p) != nil {
		return nil, ErrUnavailable
	}
	// Match the complete schema and field order, including explicit false.
	var compact bytes.Buffer
	if err := json.Compact(&compact, data); err != nil {
		return nil, ErrUnavailable
	}
	canonical, err := json.Marshal(p)
	if err != nil || !bytes.Equal(compact.Bytes(), canonical) {
		return nil, ErrUnavailable
	}
	return &p, nil
}

func syncDirectory(dir int) error {
	if err := unix.Fsync(dir); err != nil {
		return ErrUnavailable
	}
	return nil
}
