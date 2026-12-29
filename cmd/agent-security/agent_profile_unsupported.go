//go:build !darwin || !cgo

package main

func signedCodexProcess(int) bool {
	return false
}
