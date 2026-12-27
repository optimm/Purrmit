//go:build !darwin || !cgo

package github

func loadKeychainPEM(int64) ([]byte, error) {
	return nil, errAppKey
}
