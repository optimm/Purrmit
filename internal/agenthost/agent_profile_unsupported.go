//go:build !darwin || !cgo

package agenthost

func signedAgentProcess(int, string) bool {
	return false
}
