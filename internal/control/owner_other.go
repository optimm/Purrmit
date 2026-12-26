//go:build !unix

package control

import "os"

func privateStateFile(os.FileInfo) bool { return false }
