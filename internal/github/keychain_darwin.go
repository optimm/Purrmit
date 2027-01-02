//go:build darwin && cgo

package github

/*
#cgo LDFLAGS: -framework Security -framework CoreFoundation
#include <Security/Security.h>
#include <stdlib.h>
#include <string.h>

// File-based Keychains can prompt for ACL access. Disable UI at the Keychain
// Services level for each operation and restore the previous setting afterward.
#pragma clang diagnostic push
#pragma clang diagnostic ignored "-Wdeprecated-declarations"
static char app_key_service[] = "agent-security.github-app";
static char desktop_key_comment[] = "agent-security.desktop-managed.github-app.v1";

static void clear_app_key(void *data, size_t length) {
	volatile unsigned char *bytes = data;
	while (length-- > 0) {
		*bytes++ = 0;
	}
}

static SecKeychainRef open_default_keychain(Boolean *allowed) {
	if (SecKeychainGetUserInteractionAllowed(allowed) != errSecSuccess ||
	    SecKeychainSetUserInteractionAllowed(0) != errSecSuccess) {
		return NULL;
	}

	SecKeychainRef keychain = NULL;
	if (SecKeychainCopyDefault(&keychain) != errSecSuccess || keychain == NULL) {
		if (keychain != NULL) {
			CFRelease(keychain);
		}
		SecKeychainSetUserInteractionAllowed(*allowed);
		return NULL;
	}
	return keychain;
}

static OSStatus close_default_keychain(SecKeychainRef keychain, Boolean allowed) {
	CFRelease(keychain);
	return SecKeychainSetUserInteractionAllowed(allowed);
}

static size_t read_app_key(const char *account, void *out, size_t capacity) {
	Boolean allowed;
	SecKeychainRef keychain = open_default_keychain(&allowed);
	if (keychain == NULL) {
		return 0;
	}

	UInt32 length = 0;
	void *data = NULL;
	OSStatus status = SecKeychainFindGenericPassword(keychain,
	    sizeof(app_key_service) - 1, app_key_service,
	    (UInt32)strlen(account), account, &length, &data, NULL);
	size_t copied = 0;
	if (data != NULL) {
		if (status == errSecSuccess && length <= capacity) {
			memcpy(out, data, length);
			copied = length;
		}
		clear_app_key(data, length);
		SecKeychainItemFreeContent(NULL, data);
	}
	return close_default_keychain(keychain, allowed) == errSecSuccess ? copied : 0;
}

static OSStatus add_app_key(SecKeychainRef keychain,
    SecKeychainAttributeList *attributes, const void *data, UInt32 length) {
	SecAccessRef access = NULL;
	// A NULL trusted list gives unprompted access to the creating application.
	OSStatus status = SecAccessCreate(CFSTR("agent-security.github-app"), NULL, &access);
	if (status == errSecSuccess) {
		// Create the password and ownership marker together. A duplicate is
		// rejected by Keychain Services without changing the existing item.
		status = SecKeychainItemCreateFromContent(kSecGenericPasswordItemClass,
		    attributes, length, data, keychain, access, NULL);
	}
	if (access != NULL) {
		CFRelease(access);
	}
	return status;
}

static OSStatus remove_app_key(SecKeychainRef keychain,
    SecKeychainAttributeList *attributes) {
	SecKeychainSearchRef search = NULL;
	SecKeychainItemRef item = NULL;
	OSStatus status = SecKeychainSearchCreateFromAttributes(keychain,
	    kSecGenericPasswordItemClass, attributes, &search);
	if (status == errSecSuccess) {
		status = SecKeychainSearchCopyNext(search, &item);
	}
	if (status == errSecSuccess) {
		// Delete only the reference matching all three attributes.
		status = SecKeychainItemDelete(item);
	}
	if (item != NULL) {
		CFRelease(item);
	}
	if (search != NULL) {
		CFRelease(search);
	}
	return status;
}

static OSStatus change_desktop_app_key(char *account, const void *data, UInt32 length) {
	Boolean allowed;
	SecKeychainRef keychain = open_default_keychain(&allowed);
	if (keychain == NULL) {
		return errSecNotAvailable;
	}

	SecKeychainAttribute values[] = {
		{kSecServiceItemAttr, sizeof(app_key_service) - 1, app_key_service},
		{kSecAccountItemAttr, (UInt32)strlen(account), account},
		{kSecCommentItemAttr, sizeof(desktop_key_comment) - 1, desktop_key_comment},
	};
	SecKeychainAttributeList attributes = {sizeof(values) / sizeof(values[0]), values};
	OSStatus status = data != NULL
	    ? add_app_key(keychain, &attributes, data, length)
	    : remove_app_key(keychain, &attributes);
	// Report the mutation result even if restoring the UI setting fails.
	close_default_keychain(keychain, allowed);
	return status;
}
#pragma clang diagnostic pop
*/
import "C"

import (
	"strconv"
	"unsafe"

	"github.com/optimm/Purrmit/internal/keychainui"
)

func loadKeychainPEM(appID int64) ([]byte, error) {
	account := C.CString(strconv.FormatInt(appID, 10))
	defer C.free(unsafe.Pointer(account))
	buffer := make([]byte, maxPEMBytes)

	keychainui.Mutex.Lock()
	length := C.read_app_key(account, unsafe.Pointer(&buffer[0]), C.size_t(len(buffer)))
	keychainui.Mutex.Unlock()
	if length == 0 {
		clear(buffer)
		return nil, errAppKey
	}
	return buffer[:int(length)], nil
}

func addKeychainPEM(appID int64, data []byte) error {
	return changeDesktopAppKey(appID, unsafe.Pointer(&data[0]), C.UInt32(len(data)))
}

func removeKeychainPEM(appID int64) error {
	return changeDesktopAppKey(appID, nil, 0)
}

func changeDesktopAppKey(appID int64, data unsafe.Pointer, length C.UInt32) error {
	account := C.CString(strconv.FormatInt(appID, 10))
	defer C.free(unsafe.Pointer(account))

	keychainui.Mutex.Lock()
	status := C.change_desktop_app_key(account, data, length)
	keychainui.Mutex.Unlock()
	if status != C.errSecSuccess {
		return errAppKey
	}
	return nil
}
