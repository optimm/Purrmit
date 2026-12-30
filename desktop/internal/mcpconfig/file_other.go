//go:build (!darwin || ios) && (!linux || android)

package mcpconfig

func ensureDefaultCodexDir(home string) error {
	return ErrUnavailable
}

func updateConfig(path string, merge func([]byte, bool) ([]byte, error)) (bool, error) {
	return false, ErrUnavailable
}

func readConfigPath(path string) ([]byte, bool, error) {
	return nil, false, ErrUnavailable
}
