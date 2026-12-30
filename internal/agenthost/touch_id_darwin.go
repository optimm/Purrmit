//go:build darwin && cgo

package agenthost

/*
#cgo CFLAGS: -fobjc-arc
#cgo LDFLAGS: -framework Foundation -framework LocalAuthentication
#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>

bool purrmit_touch_id_available(void);
void *purrmit_touch_id_start(const char *name, size_t length);
bool purrmit_touch_id_wait(void *handle, int64_t remaining);
void purrmit_touch_id_cancel(void *handle);
void purrmit_touch_id_finish(void *handle);
*/
import "C"

import (
	"context"
	"time"
	"unsafe"
)

// TouchIDAvailable checks whether Touch ID is currently available. It does not prompt.
func TouchIDAvailable() bool {
	return bool(C.purrmit_touch_id_available())
}

func requestTouchID(ctx context.Context, name string) bool {
	deadline, ok := ctx.Deadline()
	if !ok || ctx.Err() != nil {
		return false
	}
	attempt := C.purrmit_touch_id_start((*C.char)(unsafe.Pointer(unsafe.StringData(name))), C.size_t(len(name)))
	if attempt == nil {
		return false
	}
	defer C.purrmit_touch_id_finish(attempt)
	stopped := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		C.purrmit_touch_id_cancel(attempt)
		close(stopped)
	})
	accepted := bool(C.purrmit_touch_id_wait(attempt, C.int64_t(time.Until(deadline))))
	// The cancellation callback borrows the native handle until it returns.
	if !stop() {
		<-stopped
	}
	return accepted && ctx.Err() == nil
}
