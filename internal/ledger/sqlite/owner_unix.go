//go:build unix

package sqlite

import (
	"os"
	"syscall"
)

const safeFileChecksAvailable = true

func ownedFile(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == uint32(os.Geteuid()) && stat.Nlink == 1
}
