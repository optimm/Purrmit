//go:build !darwin || !cgo

package vault

func addKeychain(string, []byte) error { return ErrUnavailable }

func listKeychain() ([]string, error) { return nil, ErrUnavailable }

func removeKeychain(string) error { return ErrUnavailable }

func readKeychain(string) ([]byte, error) { return nil, ErrUnavailable }
