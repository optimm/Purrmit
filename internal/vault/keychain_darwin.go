//go:build darwin && cgo

package vault

/*
#cgo LDFLAGS: -framework Security -framework CoreFoundation
#include <Security/Security.h>
#include <string.h>

#pragma clang diagnostic push
#pragma clang diagnostic ignored "-Wdeprecated-declarations"
static char vault_service[] = "purrmit.vault.v1";
static char vault_marker[] = "purrmit.managed.vault.v1";
static char api_marker[] = "purrmit.managed.vault.api.v1";

static SecKeychainAttribute item_marker(Boolean api) {
	if (api) {
		return (SecKeychainAttribute){kSecCommentItemAttr, sizeof(api_marker) - 1, api_marker};
	}
	return (SecKeychainAttribute){kSecCommentItemAttr, sizeof(vault_marker) - 1, vault_marker};
}

// Use a specific file-based Keychain and disable its interaction prompts.
static SecKeychainRef open_vault_keychain(Boolean *allowed) {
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

static void close_vault_keychain(SecKeychainRef keychain, Boolean allowed) {
	CFRelease(keychain);
	SecKeychainSetUserInteractionAllowed(allowed);
}

static OSStatus add_vault_item(SecKeychainRef keychain, void *name,
    UInt32 name_length, const void *secret, UInt32 secret_length, Boolean api) {
	SecKeychainAttribute values[] = {
		{kSecServiceItemAttr, sizeof(vault_service) - 1, vault_service},
		item_marker(api),
		{kSecAccountItemAttr, name_length, name},
	};
	SecKeychainAttributeList attributes = {3, values};
	SecAccessRef access = NULL;
	// A NULL trusted list gives unprompted access to the creating application.
	OSStatus status = SecAccessCreate(CFSTR("purrmit.vault.v1"), NULL, &access);
	if (status == errSecSuccess) {
		status = SecKeychainItemCreateFromContent(kSecGenericPasswordItemClass,
		    &attributes, secret_length, secret, keychain, access, NULL);
	}
	if (access != NULL) {
		CFRelease(access);
	}
	return status;
}

static OSStatus search_vault_items(SecKeychainRef keychain, void *name,
    UInt32 name_length, Boolean api, SecKeychainSearchRef *search) {
	SecKeychainAttribute values[] = {
		{kSecServiceItemAttr, sizeof(vault_service) - 1, vault_service},
		item_marker(api),
		{kSecAccountItemAttr, name_length, name},
	};
	SecKeychainAttributeList attributes = {name != NULL ? 3 : 2, values};
	return SecKeychainSearchCreateFromAttributes(keychain,
	    kSecGenericPasswordItemClass, &attributes, search);
}

static OSStatus next_vault_name(SecKeychainSearchRef search, void *name,
    UInt32 capacity, UInt32 *length) {
	SecKeychainItemRef item = NULL;
	OSStatus status = SecKeychainSearchCopyNext(search, &item);
	if (status == errSecSuccess && item == NULL) {
		status = errSecNotAvailable;
	}
	if (status == errSecSuccess) {
		SecKeychainAttribute account = {kSecAccountItemAttr, 0, NULL};
		SecKeychainAttributeList attributes = {1, &account};
		// Leave the data outputs NULL so the password is never requested.
		status = SecKeychainItemCopyContent(item, NULL, &attributes, NULL, NULL);
		// Only a search result of errSecItemNotFound signals exhaustion.
		if (status == errSecItemNotFound) {
			status = errSecNotAvailable;
		}
		*length = 0;
		if (status == errSecSuccess && account.data != NULL && account.length <= capacity) {
			memcpy(name, account.data, account.length);
			*length = account.length;
		}
		SecKeychainItemFreeContent(&attributes, NULL);
	}
	if (item != NULL) {
		CFRelease(item);
	}
	return status;
}

static OSStatus read_vault_item(SecKeychainRef keychain, void *name,
    UInt32 name_length, void *buffer, UInt32 capacity, UInt32 *length, Boolean api) {
	SecKeychainSearchRef search = NULL;
	SecKeychainItemRef item = NULL;
	OSStatus status = search_vault_items(keychain, name, name_length, api, &search);
	if (status == errSecSuccess && search == NULL) {
		status = errSecNotAvailable;
	}
	if (status == errSecSuccess) {
		status = SecKeychainSearchCopyNext(search, &item);
	}
	if (status == errSecSuccess && item == NULL) {
		status = errSecNotAvailable;
	}
	if (status == errSecSuccess) {
		void *secret = NULL;
		UInt32 secret_length = 0;
		status = SecKeychainItemCopyContent(item, NULL, NULL, &secret_length, &secret);
		if (status == errSecSuccess) {
			if (secret == NULL || secret_length == 0 || secret_length > capacity) {
				status = errSecNotAvailable;
			} else {
				memcpy(buffer, secret, secret_length);
				*length = secret_length;
			}
		}
		if (secret != NULL) {
			volatile unsigned char *bytes = secret;
			for (UInt32 i = 0; i < secret_length; i++) {
				bytes[i] = 0;
			}
			SecKeychainItemFreeContent(NULL, secret);
		}
	}
	if (item != NULL) {
		CFRelease(item);
	}
	if (search != NULL) {
		CFRelease(search);
	}
	return status;
}

static OSStatus remove_vault_item(SecKeychainRef keychain, void *name, UInt32 name_length, Boolean api) {
	SecKeychainSearchRef search = NULL;
	SecKeychainItemRef item = NULL;
	OSStatus status = search_vault_items(keychain, name, name_length, api, &search);
	if (status == errSecSuccess && search == NULL) {
		status = errSecNotAvailable;
	}
	if (status == errSecSuccess) {
		status = SecKeychainSearchCopyNext(search, &item);
	}
	if (status == errSecSuccess && item == NULL) {
		status = errSecNotAvailable;
	}
	if (status == errSecSuccess) {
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

static void release_vault_search(SecKeychainSearchRef search) {
	CFRelease(search);
}
#pragma clang diagnostic pop
*/
import "C"

import (
	"unsafe"

	"github.com/optimm/Purrmit/internal/keychainui"
)

func addKeychain(name string, secret []byte, kind entryKind) error {
	keychainui.Mutex.Lock()
	defer keychainui.Mutex.Unlock()

	var allowed C.Boolean
	keychain := C.open_vault_keychain(&allowed)
	if keychain == 0 {
		return ErrUnavailable
	}
	defer C.close_vault_keychain(keychain, allowed)

	status := C.add_vault_item(keychain,
		unsafe.Pointer(unsafe.StringData(name)), C.UInt32(len(name)),
		unsafe.Pointer(unsafe.SliceData(secret)), C.UInt32(len(secret)), C.Boolean(kind))
	switch status {
	case C.errSecSuccess:
		return nil
	case C.errSecDuplicateItem:
		return ErrExists
	default:
		return ErrUnavailable
	}
}

func listKeychain() ([]string, error) {
	keychainui.Mutex.Lock()
	defer keychainui.Mutex.Unlock()

	var allowed C.Boolean
	keychain := C.open_vault_keychain(&allowed)
	if keychain == 0 {
		return nil, ErrUnavailable
	}
	defer C.close_vault_keychain(keychain, allowed)

	names, err := listKeychainKind(keychain, []string{}, secretEntry)
	if err != nil {
		return nil, err
	}
	return listKeychainKind(keychain, names, apiEntry)
}

func listKeychainKind(keychain C.SecKeychainRef, names []string, kind entryKind) ([]string, error) {
	var search C.SecKeychainSearchRef
	status := C.search_vault_items(keychain, nil, 0, C.Boolean(kind), &search)
	if search != 0 {
		defer C.release_vault_search(search)
	}
	if status == C.errSecItemNotFound {
		return names, nil
	}
	if status != C.errSecSuccess || search == 0 {
		return nil, ErrUnavailable
	}
	var buffer [maxNameBytes]byte
	for {
		var length C.UInt32
		status := C.next_vault_name(search, unsafe.Pointer(&buffer[0]), C.UInt32(len(buffer)), &length)
		switch status {
		case C.errSecItemNotFound:
			return names, nil
		case C.errSecSuccess:
			name := string(buffer[:int(length)])
			if ValidName(name) {
				names = append(names, name)
			}
		default:
			return nil, ErrUnavailable
		}
	}
}

func removeKeychain(name string) error {
	keychainui.Mutex.Lock()
	defer keychainui.Mutex.Unlock()

	var allowed C.Boolean
	keychain := C.open_vault_keychain(&allowed)
	if keychain == 0 {
		return ErrUnavailable
	}
	defer C.close_vault_keychain(keychain, allowed)

	nameBytes := unsafe.Pointer(unsafe.StringData(name))
	nameLength := C.UInt32(len(name))
	status := C.remove_vault_item(keychain, nameBytes, nameLength, C.Boolean(secretEntry))
	if status == C.errSecItemNotFound {
		status = C.remove_vault_item(keychain, nameBytes, nameLength, C.Boolean(apiEntry))
	}
	switch status {
	case C.errSecSuccess:
		return nil
	case C.errSecItemNotFound:
		return ErrNotFound
	default:
		return ErrUnavailable
	}
}

func readKeychain(name string, kind entryKind) ([]byte, error) {
	keychainui.Mutex.Lock()
	defer keychainui.Mutex.Unlock()

	var allowed C.Boolean
	keychain := C.open_vault_keychain(&allowed)
	if keychain == 0 {
		return nil, ErrUnavailable
	}
	defer C.close_vault_keychain(keychain, allowed)

	buffer := make([]byte, MaxBytes)
	var length C.UInt32
	status := C.read_vault_item(keychain, unsafe.Pointer(unsafe.StringData(name)),
		C.UInt32(len(name)), unsafe.Pointer(&buffer[0]), C.UInt32(len(buffer)), &length, C.Boolean(kind))
	switch status {
	case C.errSecSuccess:
		return buffer[:int(length)], nil
	case C.errSecItemNotFound:
		clear(buffer)
		return nil, ErrNotFound
	default:
		clear(buffer)
		return nil, ErrUnavailable
	}
}
