//go:build !darwin || !cgo

package github

func loadKeychainPEM(int64) ([]byte, error) {
	return nil, errAppKey
}

func addKeychainPEM(int64, []byte) error {
	return errAppKey
}

func removeKeychainPEM(int64) error {
	return errAppKey
}
