//go:build unix

package control

import (
	"os"
	"syscall"
)

func privateStateFile(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == uint32(os.Geteuid()) && stat.Nlink == 1 &&
		info.Mode().IsRegular() && info.Mode().Perm() == 0600
}
