//go:build darwin && desktop && production

package main

/*
#include <stdlib.h>
#include "credentials_native_darwin.h"
*/
import "C"

import (
	"unsafe"

	"github.com/optimm/Purrmit/internal/vault"
)

func promptCredentialSecret(name string) ([]byte, error) {
	nativeName := C.CString(name)
	defer C.free(unsafe.Pointer(nativeName))
	secret := make([]byte, vault.MaxBytes)
	length := C.agentSecurityPromptCredential(nativeName, (*C.uchar)(unsafe.SliceData(secret)), C.int(len(secret)))
	if length > 0 && int(length) <= len(secret) {
		return secret[:int(length)], nil
	}
	clear(secret)
	switch length {
	case C.agentSecurityCredentialCanceled:
		return nil, errVaultCanceled
	case C.agentSecurityCredentialInvalid:
		return nil, errCredentialSecret
	default:
		return nil, errVaultDialog
	}
}

func confirmAPICredential(name, method, endpoint string) (bool, error) {
	nativeName := C.CString(name)
	defer C.free(unsafe.Pointer(nativeName))
	nativeMethod := C.CString(method)
	defer C.free(unsafe.Pointer(nativeMethod))
	nativeEndpoint := C.CString(endpoint)
	defer C.free(unsafe.Pointer(nativeEndpoint))
	switch C.agentSecurityConfirmAPICredential(nativeName, nativeMethod, nativeEndpoint) {
	case 1:
		return true, nil
	case C.agentSecurityCredentialCanceled:
		return false, nil
	default:
		return false, errVaultDialog
	}
}

func confirmRemoveCredential(name string) (bool, error) {
	nativeName := C.CString(name)
	defer C.free(unsafe.Pointer(nativeName))
	switch C.agentSecurityConfirmCredentialRemoval(nativeName) {
	case 1:
		return true, nil
	case C.agentSecurityCredentialCanceled:
		return false, nil
	default:
		return false, errVaultDialog
	}
}
