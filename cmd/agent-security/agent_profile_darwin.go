//go:build darwin && cgo

package main

/*
#cgo LDFLAGS: -framework CoreFoundation -framework Security
#include <CoreFoundation/CoreFoundation.h>
#include <Security/Security.h>

static bool verify_codex_process(int pid) {
	CFNumberRef process = CFNumberCreate(kCFAllocatorDefault, kCFNumberIntType, &pid);
	if (process == NULL) {
		return false;
	}
	const void *keys[] = {kSecGuestAttributePid};
	const void *values[] = {process};
	CFDictionaryRef attributes = CFDictionaryCreate(kCFAllocatorDefault, keys, values, 1,
	    &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
	CFRelease(process);
	if (attributes == NULL) {
		return false;
	}

	SecCodeRef code = NULL;
	OSStatus status = SecCodeCopyGuestWithAttributes(NULL, attributes, kSecCSDefaultFlags, &code);
	CFRelease(attributes);
	if (status != errSecSuccess || code == NULL) {
		return false;
	}

	SecRequirementRef requirement = NULL;
	status = SecRequirementCreateWithString(
	    CFSTR("anchor apple generic and certificate leaf[subject.OU] = \"2DC432GLL2\" and identifier \"codex\""),
	    kSecCSDefaultFlags, &requirement);
	bool verified = status == errSecSuccess && requirement != NULL &&
	    SecCodeCheckValidity(code, kSecCSDefaultFlags, requirement) == errSecSuccess;
	if (requirement != NULL) {
		CFRelease(requirement);
	}
	CFRelease(code);
	return verified;
}
*/
import "C"

func signedCodexProcess(pid int) bool {
	return bool(C.verify_codex_process(C.int(pid)))
}
