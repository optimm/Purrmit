//go:build darwin && cgo

package github

/*
#cgo LDFLAGS: -framework Security -framework CoreFoundation
#include <Security/Security.h>
#include <stdlib.h>
#include <string.h>

// File-based Keychains can prompt for ACL access, so disable UI at the
// Keychain Services level for the duration of this lookup.
#pragma clang diagnostic push
#pragma clang diagnostic ignored "-Wdeprecated-declarations"
static void clear_app_key(void *data, size_t length) {
	volatile unsigned char *bytes = data;
	while (length-- > 0) {
		*bytes++ = 0;
	}
}

static size_t read_app_key(const char *account, void *out, size_t capacity) {
	const char service[] = "agent-security.github-app";
	Boolean allowed;
	if (SecKeychainGetUserInteractionAllowed(&allowed) != errSecSuccess ||
	    SecKeychainSetUserInteractionAllowed(0) != errSecSuccess) {
		return 0;
	}

	SecKeychainRef keychain = NULL;
	UInt32 length = 0;
	void *data = NULL;
	OSStatus status = SecKeychainCopyDefault(&keychain);
	if (status == errSecSuccess && keychain != NULL) {
		status = SecKeychainFindGenericPassword(keychain, sizeof(service) - 1, service,
		    (UInt32)strlen(account), account, &length, &data, NULL);
	}
	if (keychain != NULL) {
		CFRelease(keychain);
	}
	OSStatus restored = SecKeychainSetUserInteractionAllowed(allowed);

	size_t copied = 0;
	if (data != NULL) {
		if (status == errSecSuccess && restored == errSecSuccess && length <= capacity) {
			memcpy(out, data, length);
			copied = length;
		}
		clear_app_key(data, length);
		SecKeychainItemFreeContent(NULL, data);
	}
	return copied;
}
#pragma clang diagnostic pop
*/
import "C"

import (
	"strconv"
	"sync"
	"unsafe"
)

var keychainUI sync.Mutex

func loadKeychainPEM(appID int64) ([]byte, error) {
	account := C.CString(strconv.FormatInt(appID, 10))
	defer C.free(unsafe.Pointer(account))
	buffer := make([]byte, maxPEMBytes)

	keychainUI.Lock()
	length := C.read_app_key(account, unsafe.Pointer(&buffer[0]), C.size_t(len(buffer)))
	keychainUI.Unlock()
	if length == 0 {
		clear(buffer)
		return nil, errAppKey
	}
	return buffer[:int(length)], nil
}
