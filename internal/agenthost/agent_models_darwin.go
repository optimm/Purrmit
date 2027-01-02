//go:build darwin && cgo

package agenthost

/*
#cgo LDFLAGS: -framework CoreFoundation -framework SystemConfiguration
#include <CoreFoundation/CoreFoundation.h>
#include <SystemConfiguration/SystemConfiguration.h>
#include <unistd.h>

static CFUserNotificationRef create_agent_approval(const UInt8 *message, CFIndex length, bool api) {
	uid_t consoleUID = 0;
	CFStringRef consoleUser = SCDynamicStoreCopyConsoleUser(NULL, &consoleUID, NULL);
	if (consoleUser == NULL) {
		return NULL;
	}
	CFRelease(consoleUser);
	if (consoleUID == 0 || consoleUID != getuid() || consoleUID != geteuid()) {
		return NULL;
	}

	CFStringRef content = CFStringCreateWithBytes(kCFAllocatorDefault, message,
	    length, kCFStringEncodingUTF8, false);
	if (content == NULL) {
		return NULL;
	}
	const void *keys[] = {
		kCFUserNotificationAlertHeaderKey,
		kCFUserNotificationAlertMessageKey,
		kCFUserNotificationDefaultButtonTitleKey,
		kCFUserNotificationAlternateButtonTitleKey,
	};
	const void *values[] = {
		api ? CFSTR("Purrmit API read access") : CFSTR("Purrmit model-list access"),
		content, CFSTR("Cancel"), CFSTR("Allow"),
	};
	CFDictionaryRef info = CFDictionaryCreate(kCFAllocatorDefault, keys, values,
	    4, &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
	CFRelease(content);
	if (info == NULL) {
		return NULL;
	}
	SInt32 status = 0;
	CFUserNotificationRef alert = CFUserNotificationCreate(kCFAllocatorDefault,
	    30, kCFUserNotificationCautionAlertLevel, &status, info);
	CFRelease(info);
	if (status != 0 && alert != NULL) {
		CFRelease(alert);
		return NULL;
	}
	return alert;
}
*/
import "C"

import (
	"context"
	"errors"
	"io"
	"os"
	"time"
	"unsafe"

	"github.com/optimm/Purrmit/internal/credentialpolicy"
	"github.com/optimm/Purrmit/internal/vault"
	"golang.org/x/sys/unix"
)

func requestAgentApproval(ctx context.Context, grant agentGrant) bool {
	if ctx.Err() != nil {
		return false
	}
	message := grant.approvalMessage()
	_, isAPI := grant.apiProfile()
	alert := C.create_agent_approval((*C.UInt8)(unsafe.Pointer(unsafe.StringData(message))), C.CFIndex(len(message)), C.bool(isAPI))
	if alert == 0 {
		return false
	}
	defer C.CFRelease(C.CFTypeRef(alert))
	cancelled := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		C.CFUserNotificationCancel(alert)
		close(cancelled)
	})
	var response C.CFOptionFlags
	status := C.CFUserNotificationReceiveResponse(alert, 30, &response)
	if !stop() {
		<-cancelled
	}
	if status != 0 {
		C.CFUserNotificationCancel(alert)
		return false
	}
	return ctx.Err() == nil && response == C.kCFUserNotificationAlternateResponse
}

func serveLocalAgent(ctx context.Context, grant agentGrant, out io.Writer) error {
	output, ok := out.(*os.File)
	if !ok {
		return errors.New("agent requires stdio streams")
	}
	in, finishIn, err := interruptibleModelFile(os.Stdin, true)
	if err != nil {
		return errors.New("agent requires interruptible stdin")
	}
	defer finishIn()
	stdout, finishOut, err := interruptibleModelFile(output, false)
	if err != nil {
		return errors.New("agent requires interruptible stdout")
	}
	defer finishOut()
	stderr := int(os.Stderr.Fd())
	restoreStderr, err := nonblockingModelFD(stderr)
	if err != nil {
		return errors.New("agent requires writable stderr for audit")
	}
	defer restoreStderr()
	return serveAgentSession(ctx, grant, credentialpolicy.Load, in, stdout, modelAuditFD(stderr), requestAgentApproval, requestTouchID, openApprovedReader)
}

func openApprovedReader(grant agentGrant) (actionReader, error) {
	store := vault.Store{}
	if profile, ok := grant.apiProfile(); ok {
		reader, err := store.OpenAPIReader(grant.name, profile.Method, profile.Endpoint, profile.Field)
		if err != nil {
			return nil, err
		}
		return reader, nil
	}
	reader, err := store.OpenModelReader(grant.name)
	if err != nil {
		return nil, err
	}
	return modelActionReader{reader}, nil
}

type modelActionReader struct{ *vault.ModelReader }

func (r modelActionReader) Read(ctx context.Context) ([]string, error) {
	return r.ListModels(ctx)
}

// The inherited stdio files may use blocking syscalls even when they are
// pipes. Wrap nonblocking duplicates so Close interrupts a pending operation.
func interruptibleModelFile(file *os.File, input bool) (*os.File, func(), error) {
	original := file.Fd()
	fd, err := unix.FcntlInt(original, unix.F_DUPFD_CLOEXEC, 0)
	if err != nil {
		return nil, nil, err
	}
	restore, err := nonblockingModelFD(int(original))
	if err != nil {
		_ = unix.Close(fd)
		return nil, nil, err
	}
	stream := os.NewFile(uintptr(fd), file.Name())
	finish := func() {
		_ = stream.Close()
		restore()
	}
	if input {
		err = stream.SetReadDeadline(time.Time{})
	} else {
		err = stream.SetWriteDeadline(time.Time{})
	}
	if err != nil {
		finish()
		return nil, nil, err
	}
	return stream, finish, nil
}

func nonblockingModelFD(fd int) (func(), error) {
	flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFL, 0)
	if err != nil {
		return nil, err
	}
	if _, err := unix.FcntlInt(uintptr(fd), unix.F_SETFL, flags|unix.O_NONBLOCK); err != nil {
		return nil, err
	}
	return func() { _, _ = unix.FcntlInt(uintptr(fd), unix.F_SETFL, flags) }, nil
}

// A client can leave stderr undrained. Drop a record on backpressure rather
// than block the grant's shutdown. Each audit record fits in one pipe write.
type modelAuditFD int

func (fd modelAuditFD) Write(line []byte) (int, error) {
	return unix.Write(int(fd), line)
}
