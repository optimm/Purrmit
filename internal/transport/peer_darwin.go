//go:build darwin && !ios

package transport

import (
	"errors"

	"golang.org/x/sys/unix"
)

func socketPeerUID(fd int) (uint32, error) {
	cred, err := unix.GetsockoptXucred(fd, unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
	if err != nil {
		return 0, err
	}
	const xucredVersion = 0
	if cred.Version != xucredVersion {
		return 0, errors.New("unexpected Unix peer credential version")
	}
	return cred.Uid, nil
}
