//go:build unix

package main

import (
	"io"
	"os"
	"syscall"
)

const maxVaultKeyBytes = 16 << 10

func readVaultKey(path string) ([]byte, error) {
	before, err := os.Lstat(path)
	if err != nil || !before.Mode().IsRegular() || before.Size() < 1 || before.Size() > maxVaultKeyBytes {
		return nil, errVaultFile
	}
	// Reject final symlinks and keep a replacement FIFO from blocking open.
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, errVaultFile
	}
	defer file.Close()
	after, err := file.Stat()
	if err != nil || !after.Mode().IsRegular() || !os.SameFile(before, after) || after.Size() < 1 || after.Size() > maxVaultKeyBytes {
		return nil, errVaultFile
	}
	data := make([]byte, maxVaultKeyBytes+1)
	n, err := io.ReadFull(file, data)
	if err != io.ErrUnexpectedEOF || n == 0 {
		clear(data)
		return nil, errVaultFile
	}
	return data[:n:n], nil
}
