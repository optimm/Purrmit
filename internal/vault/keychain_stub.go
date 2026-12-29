//go:build !darwin || !cgo

package vault

func addKeychain(string, []byte, entryKind) error { return ErrUnavailable }

func listKeychain() ([]string, error) { return nil, ErrUnavailable }

func removeKeychain(string) error { return ErrUnavailable }

func readKeychain(string, entryKind) ([]byte, error) { return nil, ErrUnavailable }
