//go:build darwin && cgo

package agenthost

/*
#cgo LDFLAGS: -framework CoreFoundation -framework Security
#include <CoreFoundation/CoreFoundation.h>
#include <Security/Security.h>

static bool verify_agent_process(int pid, bool claude) {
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
	CFStringRef description = claude
	    ? CFSTR("anchor apple generic and certificate leaf[subject.OU] = \"Q6L2SF6YDW\" and identifier \"com.anthropic.claude-code\"")
	    : CFSTR("anchor apple generic and certificate leaf[subject.OU] = \"2DC432GLL2\" and identifier \"codex\"");
	status = SecRequirementCreateWithString(description, kSecCSDefaultFlags, &requirement);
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

import "github.com/optimm/Purrmit/internal/agentprofile"

func signedAgentProcess(pid int, agent string) bool {
	switch agent {
	case agentprofile.AgentCodex:
		return bool(C.verify_agent_process(C.int(pid), false))
	case agentprofile.AgentClaude:
		return bool(C.verify_agent_process(C.int(pid), true))
	default:
		return false
	}
}
