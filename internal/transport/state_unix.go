//go:build (darwin && !ios) || (linux && !android)

package transport

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

const socketName = "ctl.sock"

type stateDirectory struct {
	fd   int
	path string
	stat unix.Stat_t
}

func openState(dir string, create bool) (*stateDirectory, error) {
	if dir == "" {
		return nil, errors.New("control state directory is empty")
	}
	path, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if len(filepath.Join(path, socketName)) >= len(unix.RawSockaddrUnix{}.Path) {
		return nil, errors.New("control socket path is too long")
	}
	if create {
		if err := os.Mkdir(path, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, fmt.Errorf("create control state directory: %w", err)
		}
	}
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("open control state directory: %w", err)
	}
	state := &stateDirectory{fd: fd, path: path}
	if err := unix.Fstat(fd, &state.stat); err != nil {
		unix.Close(fd)
		return nil, fmt.Errorf("inspect control state directory: %w", err)
	}
	if state.stat.Uid != uint32(os.Geteuid()) || state.stat.Mode&07777 != 0700 {
		unix.Close(fd)
		return nil, errors.New("control state directory must be owned by the broker user with mode 0700")
	}
	return state, nil
}

func (s *stateDirectory) lock() error {
	err := unix.Flock(s.fd, unix.LOCK_EX|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) {
		return errors.New("control state directory is already locked by a broker")
	}
	if err != nil {
		return fmt.Errorf("lock control state directory: %w", err)
	}
	return nil
}

func (s *stateDirectory) verifyPath() error {
	var current unix.Stat_t
	if err := unix.Lstat(s.path, &current); err != nil {
		return fmt.Errorf("inspect control state directory: %w", err)
	}
	if !sameInode(s.stat, current) || s.stat.Mode != current.Mode || s.stat.Uid != current.Uid {
		return errors.New("control state directory changed")
	}
	return nil
}

func (s *stateDirectory) socketPath() string {
	return filepath.Join(s.path, socketName)
}

func (s *stateDirectory) socket() (unix.Stat_t, error) {
	var stat unix.Stat_t
	if err := unix.Fstatat(s.fd, socketName, &stat, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return stat, err
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFSOCK || stat.Uid != s.stat.Uid || stat.Nlink != 1 {
		return stat, errors.New("control socket must be a single-link socket owned by the broker user")
	}
	return stat, nil
}

func (s *stateDirectory) clearStaleSocket(ctx context.Context) error {
	if err := s.verifyPath(); err != nil {
		return err
	}
	stat, err := s.socket()
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("inspect existing control socket: %w", err)
	}
	// A directory lock excludes other broker processes; the probe also
	// protects a listener created by another program that doesn't lock it.
	dial := net.Dialer{Timeout: time.Second}
	conn, err := dial.DialContext(ctx, "unix", s.socketPath())
	if err == nil {
		conn.Close()
		return errors.New("control socket already has a listener")
	}
	if !errors.Is(err, unix.ECONNREFUSED) {
		return fmt.Errorf("check whether control socket is stale: %w", err)
	}
	if err := s.verifyPath(); err != nil {
		return err
	}
	return s.removeSocket(stat)
}

func (s *stateDirectory) removeSocket(expected unix.Stat_t) error {
	current, err := s.socket()
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("inspect control socket before removal: %w", err)
	}
	if !sameInode(expected, current) {
		return errors.New("control socket changed")
	}
	if err := unix.Unlinkat(s.fd, socketName, 0); err != nil && !errors.Is(err, unix.ENOENT) {
		return fmt.Errorf("remove control socket: %w", err)
	}
	return nil
}

func sameInode(a, b unix.Stat_t) bool {
	return a.Dev == b.Dev && a.Ino == b.Ino
}
