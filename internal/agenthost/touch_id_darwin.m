//go:build darwin && cgo

#import <Foundation/Foundation.h>
#import <LocalAuthentication/LocalAuthentication.h>
#import <dispatch/dispatch.h>
#include <stdbool.h>
#include <stdatomic.h>

enum touch_id_result { Pending, Denied, Accepted };

@interface PurrmitTouchIDAttempt : NSObject {
@public
    _Atomic enum touch_id_result result;
    LAContext *context;
    dispatch_semaphore_t completed;
}
@end

@implementation PurrmitTouchIDAttempt
@end

static bool can_evaluate_touch_id(LAContext *context) {
    return [context canEvaluatePolicy:LAPolicyDeviceOwnerAuthenticationWithBiometrics error:NULL] &&
        context.biometryType == LABiometryTypeTouchID;
}

bool purrmit_touch_id_available(void) {
    @autoreleasepool {
        LAContext *context = [LAContext new];
        bool available = can_evaluate_touch_id(context);
        [context invalidate];
        return available;
    }
}

static void complete(PurrmitTouchIDAttempt *attempt, enum touch_id_result result) {
    enum touch_id_result expected = Pending;
    if (atomic_compare_exchange_strong(&attempt->result, &expected, result)) {
        dispatch_semaphore_signal(attempt->completed);
    }
}

void *purrmit_touch_id_start(const char *name, size_t length) {
    @autoreleasepool {
        NSString *profile = [[NSString alloc] initWithBytes:name length:length encoding:NSUTF8StringEncoding];
        if (profile.length == 0) {
            return NULL;
        }
        NSString *reason = [NSString stringWithFormat:@"Authenticate to approve agent profile “%@”.", profile];
        PurrmitTouchIDAttempt *attempt = [PurrmitTouchIDAttempt new];
        atomic_init(&attempt->result, Pending);
        attempt->completed = dispatch_semaphore_create(0);
        attempt->context = [LAContext new];
        attempt->context.localizedFallbackTitle = @"";
        attempt->context.touchIDAuthenticationAllowableReuseDuration = 0;

        dispatch_async(dispatch_get_global_queue(QOS_CLASS_USER_INITIATED, 0), ^{
            @autoreleasepool {
                if (atomic_load(&attempt->result) != Pending || !can_evaluate_touch_id(attempt->context)) {
                    complete(attempt, Denied);
                    return;
                }
                if (atomic_load(&attempt->result) == Pending) {
                    [attempt->context evaluatePolicy:LAPolicyDeviceOwnerAuthenticationWithBiometrics
                                      localizedReason:reason
                                                reply:^(BOOL success, NSError *error) {
                        complete(attempt, success && error == nil ? Accepted : Denied);
                    }];
                }
            }
        });
        return (__bridge_retained void *)attempt;
    }
}

bool purrmit_touch_id_wait(void *handle, int64_t remaining) {
    PurrmitTouchIDAttempt *attempt = (__bridge PurrmitTouchIDAttempt *)handle;
    return remaining > 0 &&
        dispatch_semaphore_wait(attempt->completed, dispatch_time(DISPATCH_TIME_NOW, remaining)) == 0 &&
        atomic_load(&attempt->result) == Accepted;
}

void purrmit_touch_id_cancel(void *handle) {
    complete((__bridge PurrmitTouchIDAttempt *)handle, Denied);
}

void purrmit_touch_id_finish(void *handle) {
    PurrmitTouchIDAttempt *attempt = (__bridge_transfer PurrmitTouchIDAttempt *)handle;
    complete(attempt, Denied);
    // The framework delivers its reply on a private queue. Invalidation may
    // trigger that reply, so perform it away from the waiter and the reply.
    dispatch_async(dispatch_get_global_queue(QOS_CLASS_USER_INITIATED, 0), ^{
        @autoreleasepool {
            [attempt->context invalidate];
        }
    });
}
