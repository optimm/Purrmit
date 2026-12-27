//go:build linux && !android

package worker

import (
	"bufio"
	"errors"
	"io"
	"net"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

const workerID = 65532

func verifyIsolation() error {
	if err := verifyEnvironment(os.Environ()); err != nil {
		return err
	}
	if err := verifyIdentity(); err != nil {
		return err
	}
	status, err := os.Open("/proc/self/status")
	if err != nil {
		return errors.New("worker cannot inspect process restrictions")
	}
	defer status.Close()
	if err := verifyProcessStatus(status); err != nil {
		return err
	}
	var root unix.Statfs_t
	if err := unix.Statfs("/", &root); err != nil || root.Flags&unix.ST_RDONLY == 0 {
		return errors.New("worker requires a read-only root filesystem")
	}
	for _, path := range []string{"/var/run/docker.sock", "/run/docker.sock"} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			return errors.New("worker cannot verify that Docker socket paths are absent")
		}
	}
	return verifyNoEgress()
}

func verifyIdentity() error {
	ruid, euid, suid := unix.Getresuid()
	rgid, egid, sgid := unix.Getresgid()
	if ruid != workerID || euid != workerID || suid != workerID || rgid != workerID || egid != workerID || sgid != workerID {
		return errors.New("worker requires UID and GID 65532")
	}
	groups, err := unix.Getgroups()
	if err != nil {
		return errors.New("worker cannot inspect supplementary groups")
	}
	for _, group := range groups {
		if group != workerID {
			return errors.New("worker has an unexpected supplementary group")
		}
	}
	return nil
}

func verifyProcessStatus(status io.Reader) error {
	expected := map[string]string{
		"CapInh":     "0000000000000000",
		"CapPrm":     "0000000000000000",
		"CapEff":     "0000000000000000",
		"CapBnd":     "0000000000000000",
		"CapAmb":     "0000000000000000",
		"NoNewPrivs": "1",
	}
	const maxStatusBytes = 32 << 10
	scan := bufio.NewScanner(io.LimitReader(status, maxStatusBytes))
	for scan.Scan() {
		key, value, _ := strings.Cut(scan.Text(), ":")
		if want, ok := expected[key]; ok {
			if strings.TrimSpace(value) != want {
				return errors.New("worker requires all capabilities dropped and no-new-privileges")
			}
			delete(expected, key)
		}
	}
	if scan.Err() != nil || len(expected) != 0 {
		return errors.New("worker cannot verify process restrictions")
	}
	return nil
}

func verifyNoEgress() error {
	interfaces, err := net.Interfaces()
	if err != nil || len(interfaces) != 1 || interfaces[0].Flags&net.FlagLoopback == 0 {
		return errors.New("worker requires a loopback-only network")
	}
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return errors.New("worker cannot inspect external routing")
	}
	defer unix.Close(fd)
	// UDP connect checks the route to the reserved TEST-NET-1 address without sending a datagram.
	destination := &unix.SockaddrInet4{Port: 9, Addr: [4]byte{192, 0, 2, 1}}
	if err := unix.Connect(fd, destination); !errors.Is(err, unix.ENETUNREACH) && !errors.Is(err, unix.EHOSTUNREACH) {
		return errors.New("worker could not verify that external routing is unavailable")
	}
	return nil
}
