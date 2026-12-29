//go:build linux && !android

package agentprofile

import "golang.org/x/sys/unix"

func publish(dir int, name string) error {
	return unix.Renameat2(dir, pendingFile, dir, name, unix.RENAME_NOREPLACE)
}
