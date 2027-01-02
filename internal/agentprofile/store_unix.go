//go:build (darwin && !ios) || (linux && !android)

package agentprofile

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/optimm/Purrmit/internal/vault"
	"golang.org/x/sys/unix"
)

const (
	maxProfiles = 64
	maxBytes    = 1024
	fileSuffix  = ".json"
	pendingFile = ".pending"
)

const directoryFlags = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC

type storedProfile struct {
	Profile
	Generation string
}

// List returns profiles sorted by name.
func List() ([]Profile, error) {
	dir, err := openProfiles(false, false)
	if errors.Is(err, ErrNotFound) {
		return []Profile{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	names, err := profileNames(dir)
	if err != nil {
		return nil, err
	}
	profiles := make([]Profile, 0, len(names))
	for _, name := range names {
		p, err := readProfile(int(dir.Fd()), name)
		if err != nil {
			return nil, ErrUnavailable
		}
		profiles = append(profiles, p)
	}
	return profiles, nil
}

// Load retrieves one profile by name.
func Load(name string) (Profile, error) {
	if !vault.ValidName(name) {
		return Profile{}, ErrInvalid
	}
	dir, err := openProfiles(false, false)
	if err != nil {
		return Profile{}, err
	}
	defer dir.Close()
	return readProfile(int(dir.Fd()), name)
}

// Create stores p if its name is unused.
func Create(p Profile) error {
	if err := Validate(p); err != nil {
		return err
	}
	dir, err := openProfiles(true, true)
	if err != nil {
		return err
	}
	defer dir.Close()
	fd := int(dir.Fd())
	names, err := profileNames(dir)
	if err != nil {
		return err
	}
	if _, exists := slices.BinarySearch(names, p.Name); exists {
		return ErrExists
	}
	if len(names) == maxProfiles {
		return ErrUnavailable
	}
	// A process interrupted before publication may have left its staging file.
	if err := unix.Unlinkat(fd, pendingFile, 0); err != nil && !errors.Is(err, unix.ENOENT) {
		return ErrUnavailable
	}
	temp, err := unix.Openat(fd, pendingFile, unix.O_CREAT|unix.O_EXCL|unix.O_WRONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return ErrUnavailable
	}
	defer unix.Unlinkat(fd, pendingFile, 0)
	file := os.NewFile(uintptr(temp), pendingFile)
	if err := writeProfile(file, p); err != nil {
		file.Close()
		return ErrUnavailable
	}
	if err := file.Close(); err != nil {
		return ErrUnavailable
	}
	if err := publish(fd, p.Name+fileSuffix); errors.Is(err, unix.EEXIST) {
		return ErrExists
	} else if err != nil {
		return ErrUnavailable
	}
	return nil
}

// Delete removes a stored profile.
func Delete(name string) error {
	if !vault.ValidName(name) {
		return ErrInvalid
	}
	dir, err := openProfiles(false, true)
	if err != nil {
		return err
	}
	defer dir.Close()
	fd := int(dir.Fd())
	if _, err := readProfile(fd, name); err != nil {
		return err
	}
	if err := unix.Unlinkat(fd, name+fileSuffix, 0); err != nil {
		return ErrUnavailable
	}
	return nil
}

func openProfiles(create, exclusive bool) (*os.File, error) {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return nil, ErrUnavailable
	}
	homeFD, err := unix.Open(filepath.Clean(home), directoryFlags, 0)
	if err != nil {
		return nil, ErrUnavailable
	}
	defer unix.Close(homeFD)
	var homeStat unix.Stat_t
	if err := unix.Fstat(homeFD, &homeStat); err != nil || homeStat.Uid != uint32(os.Geteuid()) || homeStat.Mode&0022 != 0 {
		return nil, ErrUnavailable
	}
	root, err := privateDirectory(homeFD, ".purrmit", create)
	if err != nil {
		return nil, err
	}
	defer unix.Close(root)
	profiles, err := privateDirectory(root, "profiles", create)
	if err != nil {
		return nil, err
	}
	lock := unix.LOCK_SH
	if exclusive {
		lock = unix.LOCK_EX
	}
	deadline := time.Now().Add(25 * time.Millisecond)
	for {
		err := unix.Flock(profiles, lock|unix.LOCK_NB)
		if err == nil {
			return os.NewFile(uintptr(profiles), "profiles"), nil
		}
		if !errors.Is(err, unix.EWOULDBLOCK) || !time.Now().Before(deadline) {
			unix.Close(profiles)
			return nil, ErrUnavailable
		}
		time.Sleep(time.Millisecond)
	}
}

func privateDirectory(parent int, name string, create bool) (int, error) {
	if create {
		if err := unix.Mkdirat(parent, name, 0700); err != nil && !errors.Is(err, unix.EEXIST) {
			return -1, ErrUnavailable
		}
	}
	fd, err := unix.Openat(parent, name, directoryFlags, 0)
	if errors.Is(err, unix.ENOENT) {
		return -1, ErrNotFound
	}
	if err != nil {
		return -1, ErrUnavailable
	}
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil || stat.Uid != uint32(os.Geteuid()) || stat.Mode&07777 != 0700 {
		unix.Close(fd)
		return -1, ErrUnavailable
	}
	return fd, nil
}

func profileNames(dir *os.File) ([]string, error) {
	entries, err := dir.Readdirnames(maxProfiles + 3)
	if err != nil && !errors.Is(err, io.EOF) || len(entries) > maxProfiles+2 {
		return nil, ErrUnavailable
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry == pendingFile || entry == ".DS_Store" {
			continue
		}
		name, ok := strings.CutSuffix(entry, fileSuffix)
		if !ok || !vault.ValidName(name) {
			return nil, ErrUnavailable
		}
		names = append(names, name)
	}
	if len(names) > maxProfiles {
		return nil, ErrUnavailable
	}
	slices.Sort(names)
	return names, nil
}

func writeProfile(file *os.File, p Profile) error {
	if err := file.Chmod(0600); err != nil {
		return err
	}
	var generation [16]byte
	if _, err := rand.Read(generation[:]); err != nil {
		return err
	}
	record := storedProfile{Profile: p, Generation: hex.EncodeToString(generation[:])}
	if err := json.NewEncoder(file).Encode(record); err != nil {
		return err
	}
	return file.Sync()
}

func readProfile(dir int, name string) (Profile, error) {
	fd, err := unix.Openat(dir, name+fileSuffix, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ENOENT) {
		return Profile{}, ErrNotFound
	}
	if err != nil {
		return Profile{}, ErrUnavailable
	}
	file := os.NewFile(uintptr(fd), "profile")
	defer file.Close()
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil || stat.Uid != uint32(os.Geteuid()) ||
		stat.Mode&(unix.S_IFMT|07777) != unix.S_IFREG|0600 || stat.Nlink != 1 || stat.Size > maxBytes {
		return Profile{}, ErrUnavailable
	}
	data, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil || len(data) > maxBytes {
		return Profile{}, ErrUnavailable
	}
	var record storedProfile
	if err := json.Unmarshal(data, &record); err != nil || record.Name != name || Validate(record.Profile) != nil {
		return Profile{}, ErrUnavailable
	}
	// Only the exact stored schema is accepted, including field casing and uniqueness.
	var compact bytes.Buffer
	if err := json.Compact(&compact, data); err != nil {
		return Profile{}, ErrUnavailable
	}
	canonical, err := json.Marshal(record)
	if err != nil || !bytes.Equal(compact.Bytes(), canonical) {
		return Profile{}, ErrUnavailable
	}
	generation, err := hex.DecodeString(record.Generation)
	if err != nil || len(generation) != len(record.generation) || hex.EncodeToString(generation) != record.Generation {
		return Profile{}, ErrUnavailable
	}
	copy(record.generation[:], generation)
	return record.Profile, nil
}
