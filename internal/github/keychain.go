package github

// AddAppKey validates and imports a GitHub App signing key into the default
// Keychain. An existing entry for the App ID is left alone. The caller owns
// data and should clear it after use.
func AddAppKey(appID int64, data []byte) error {
	if appID <= 0 || validateAppKeyPEM(data) != nil {
		return errAppKey
	}
	return addKeychainPEM(appID, data)
}

// VerifyAppKey checks that this process can read and parse the GitHub App
// signing key, without contacting GitHub.
func VerifyAppKey(appID int64) error {
	return verifyAppKey(appID, loadKeychainPEM)
}

func verifyAppKey(appID int64, load func(int64) ([]byte, error)) error {
	if appID <= 0 {
		return errAppKey
	}
	data, err := load(appID)
	defer clear(data)
	if err != nil {
		return errAppKey
	}
	return validateAppKeyPEM(data)
}

func validateAppKeyPEM(data []byte) error {
	if len(data) > maxPEMBytes {
		return errAppKey
	}
	_, err := parseRSAKey(data)
	return err
}

// RemoveAppKey deletes a desktop-managed signing key from the default Keychain.
func RemoveAppKey(appID int64) error {
	if appID <= 0 {
		return errAppKey
	}
	return removeKeychainPEM(appID)
}
