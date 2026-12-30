//go:build !darwin || !cgo

package agenthost

// TouchIDAvailable checks whether Touch ID is currently available. It does not prompt.
func TouchIDAvailable() bool {
	return false
}
