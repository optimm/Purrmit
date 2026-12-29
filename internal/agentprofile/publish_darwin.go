//go:build darwin && !ios

package agentprofile

import "golang.org/x/sys/unix"

func publish(dir int, name string) error {
	return unix.RenameatxNp(dir, pendingFile, dir, name, unix.RENAME_EXCL)
}
