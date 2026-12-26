//go:build !unix

package sqlite

import "os"

const safeFileChecksAvailable = false

func ownedFile(os.FileInfo) bool { return false }
