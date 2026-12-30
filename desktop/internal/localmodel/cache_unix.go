//go:build (darwin && !ios) || (linux && !android)

package localmodel

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

const (
	directoryFlags = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC
	readFlags      = unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_NONBLOCK | unix.O_CLOEXEC
)

type cacheDirectory int

func openCache(path string, create bool) (cacheDirectory, error) {
	if !filepath.IsAbs(path) {
		return -1, errCache
	}
	dir, err := unix.Open("/", directoryFlags, 0)
	if err != nil {
		return -1, errCache
	}
	uid := uint32(os.Geteuid())
	parts := strings.Split(strings.TrimPrefix(filepath.Clean(path), "/"), "/")
	for i, part := range parts {
		next, err := unix.Openat(dir, part, directoryFlags, 0)
		if create && errors.Is(err, unix.ENOENT) {
			err = unix.Mkdirat(dir, part, 0700)
			if err == nil || errors.Is(err, unix.EEXIST) {
				next, err = unix.Openat(dir, part, directoryFlags, 0)
			}
		}
		unix.Close(dir)
		if err != nil {
			return -1, errCache
		}
		dir = next
		var stat unix.Stat_t
		if unix.Fstat(dir, &stat) != nil || !safeDirectory(stat, uid, i >= len(parts)-2) {
			unix.Close(dir)
			return -1, errCache
		}
	}
	return cacheDirectory(dir), nil
}

func safeDirectory(stat unix.Stat_t, uid uint32, private bool) bool {
	if private {
		return stat.Uid == uid && stat.Mode&0077 == 0
	}
	// A root-owned sticky directory also protects each checked child entry.
	return (stat.Uid == 0 || stat.Uid == uid) &&
		(stat.Mode&0022 == 0 || (stat.Uid == 0 && stat.Mode&unix.S_ISVTX != 0))
}

func (dir cacheDirectory) close() {
	unix.Close(int(dir))
}

func (dir cacheDirectory) modelStat() (unix.Stat_t, error) {
	var stat unix.Stat_t
	if err := unix.Fstatat(int(dir), filename, &stat, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return stat, err
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFREG || stat.Mode&0077 != 0 ||
		stat.Uid != uint32(os.Geteuid()) || stat.Nlink != 1 {
		return stat, errCache
	}
	return stat, nil
}

func (dir cacheDirectory) present(size int64) bool {
	stat, err := dir.modelStat()
	return err == nil && stat.Size == size
}

type modelFile struct {
	*os.File
	before unix.Stat_t
}

func (dir cacheDirectory) openModel(size int64) (*modelFile, error) {
	before, err := dir.modelStat()
	if err != nil {
		return nil, errCache
	}
	if before.Size != size {
		return nil, errInvalid
	}
	fd, err := unix.Openat(int(dir), filename, readFlags, 0)
	if err != nil {
		return nil, errCache
	}
	var after unix.Stat_t
	if unix.Fstat(fd, &after) != nil || !sameRevision(before, after) {
		unix.Close(fd)
		return nil, errCache
	}
	return &modelFile{File: os.NewFile(uintptr(fd), filename), before: before}, nil
}

func (dir cacheDirectory) matches(path string, file *modelFile) bool {
	reopened, err := dir.reopen(path)
	if err != nil {
		return false
	}
	defer reopened.close()
	named, err := reopened.modelStat()
	var current unix.Stat_t
	return err == nil && unix.Fstat(int(file.Fd()), &current) == nil &&
		sameRevision(file.before, current) && sameRevision(current, named)
}

func (dir cacheDirectory) reopen(path string) (cacheDirectory, error) {
	reopened, err := openCache(path, false)
	if err != nil {
		return -1, err
	}
	var original, current unix.Stat_t
	if unix.Fstat(int(dir), &original) != nil || unix.Fstat(int(reopened), &current) != nil ||
		!sameIdentity(original, current) {
		reopened.close()
		return -1, errCache
	}
	return reopened, nil
}

func openImport(source string, size int64) (*os.File, error) {
	var before unix.Stat_t
	if unix.Lstat(source, &before) != nil || before.Mode&unix.S_IFMT != unix.S_IFREG {
		return nil, errImport
	}
	if before.Size != size {
		return nil, errInvalid
	}
	fd, err := unix.Open(source, readFlags, 0)
	if err != nil {
		return nil, errImport
	}
	var after unix.Stat_t
	if unix.Fstat(fd, &after) != nil || !sameRevision(before, after) {
		unix.Close(fd)
		return nil, errImport
	}
	return os.NewFile(uintptr(fd), "selected model"), nil
}

type stagedFile struct {
	dir  cacheDirectory
	name string
	file *os.File
}

func (dir cacheDirectory) stage() (*stagedFile, error) {
	if _, err := dir.modelStat(); err != nil && !errors.Is(err, unix.ENOENT) {
		return nil, errCache
	}
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return nil, errWrite
	}
	name := ".model-" + hex.EncodeToString(random[:])
	fd, err := unix.Openat(int(dir), name,
		unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return nil, errWrite
	}
	stage := &stagedFile{dir: dir, name: name, file: os.NewFile(uintptr(fd), "staged model")}
	if stage.file.Chmod(0600) != nil {
		stage.discard()
		return nil, errWrite
	}
	return stage, nil
}

func (stage *stagedFile) publish(ctx context.Context, path string) error {
	reopened, err := stage.dir.reopen(path)
	if err != nil {
		return err
	}
	defer reopened.close()
	dir := int(reopened)
	if !stage.isCurrent() {
		return errCache
	}
	_, err = reopened.modelStat()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	switch {
	case err == nil:
		err = unix.Renameat(dir, stage.name, dir, filename)
	case errors.Is(err, unix.ENOENT):
		// Publishing through a hard link cannot replace a newly created entry.
		err = unix.Linkat(dir, stage.name, dir, filename, 0)
	default:
		return errCache
	}
	if err != nil {
		return errWrite
	}
	return nil
}

func (stage *stagedFile) isCurrent() bool {
	var open, named unix.Stat_t
	return unix.Fstat(int(stage.file.Fd()), &open) == nil &&
		unix.Fstatat(int(stage.dir), stage.name, &named, unix.AT_SYMLINK_NOFOLLOW) == nil &&
		sameIdentity(open, named)
}

func (stage *stagedFile) discard() {
	if stage.isCurrent() {
		unix.Unlinkat(int(stage.dir), stage.name, 0)
	}
	stage.file.Close()
}

func sameIdentity(a, b unix.Stat_t) bool {
	return a.Dev == b.Dev && a.Ino == b.Ino
}

func sameRevision(a, b unix.Stat_t) bool {
	return sameIdentity(a, b) && a.Mode == b.Mode && a.Uid == b.Uid &&
		a.Size == b.Size && a.Nlink == b.Nlink && a.Mtim == b.Mtim && a.Ctim == b.Ctim
}
