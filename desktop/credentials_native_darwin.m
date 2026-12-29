//go:build darwin && desktop && production

#import <AppKit/AppKit.h>
#import "credentials_native_darwin.h"

// The caller waits until the block finishes. It retains ownership of any
// buffers, and Cocoa does not retain their addresses.
static void runCredentialDialog(dispatch_block_t work) {
    dispatch_block_t run = ^{
        @autoreleasepool {
            work();
        }
    };
    if (NSThread.isMainThread) {
        run();
    } else {
        dispatch_sync(dispatch_get_main_queue(), run);
    }
}

static NSAlert *credentialAlert(NSString *title, NSString *message, NSString *action) {
    NSAlert *alert = [NSAlert new];
    alert.messageText = title;
    alert.informativeText = message;
    [alert addButtonWithTitle:@"Cancel"].keyEquivalent = @"\033";
    [alert addButtonWithTitle:action].keyEquivalent = @"";
    return alert;
}

int agentSecurityPromptCredential(const char *name, unsigned char *buffer, int capacity) {
    __block int result = agentSecurityCredentialDialogError;
    runCredentialDialog(^{
        NSString *credentialName = [NSString stringWithUTF8String:name];
        if (!NSApp || !credentialName) {
            return;
        }
        NSAlert *alert = credentialAlert([@"Add credential " stringByAppendingString:credentialName],
            @"Enter the value to save in the default macOS Keychain.", @"Save Credential");
        NSSecureTextField *field = [[NSSecureTextField alloc] initWithFrame:NSMakeRect(0, 0, 280, 24)];
        field.placeholderString = @"Credential value";
        [field setAccessibilityLabel:@"Credential value"];
        alert.accessoryView = field;
        alert.window.initialFirstResponder = field;

        NSModalResponse response = [alert runModal];
        NSText *editor = field.currentEditor;
        if (response == NSAlertSecondButtonReturn) {
            [field validateEditing];
            // Encode straight into the caller's mutable buffer, with no
            // intermediate UTF-8 string or data object to retain the value.
            CFStringRef value = (__bridge CFStringRef)field.stringValue;
            CFIndex length = CFStringGetLength(value);
            CFIndex bytesWritten = 0;
            CFIndex consumed = CFStringGetBytes(value, CFRangeMake(0, length),
                kCFStringEncodingUTF8, 0, false, buffer, capacity, &bytesWritten);
            result = consumed == length && bytesWritten > 0 ? (int)bytesWritten : agentSecurityCredentialInvalid;
        } else {
            result = agentSecurityCredentialCanceled;
        }
        [field abortEditing];
        editor.string = @"";
        field.stringValue = @"";
    });
    return result;
}

int agentSecurityConfirmAPICredential(const char *name, const char *method, const char *endpoint) {
    __block int result = agentSecurityCredentialDialogError;
    runCredentialDialog(^{
        NSString *credentialName = [NSString stringWithUTF8String:name];
        NSString *requestMethod = [NSString stringWithUTF8String:method];
        NSString *requestEndpoint = [NSString stringWithUTF8String:endpoint];
        if (!NSApp || !credentialName || !requestMethod || !requestEndpoint) {
            return;
        }
        NSAlert *alert = credentialAlert(@"Bind API credential?",
            @"Purrmit will send this bearer token to the server below when an API read is approved.", @"Continue");
        alert.alertStyle = NSAlertStyleWarning;

        NSString *binding = [NSString stringWithFormat:@"Credential %@\n\n%@ %@",
            credentialName, requestMethod, requestEndpoint];
        NSTextField *scope = [NSTextField wrappingLabelWithString:binding];
        scope.selectable = YES;
        scope.maximumNumberOfLines = 0;
        scope.lineBreakMode = NSLineBreakByCharWrapping;
        scope.preferredMaxLayoutWidth = 380;
        NSRect bounds = NSMakeRect(0, 0, scope.preferredMaxLayoutWidth, CGFLOAT_MAX);
        bounds.size.height = ceil([scope.cell cellSizeForBounds:bounds].height);
        scope.frame = bounds;
        alert.accessoryView = scope;

        result = [alert runModal] == NSAlertSecondButtonReturn ? 1 : agentSecurityCredentialCanceled;
    });
    return result;
}

int agentSecurityConfirmCredentialRemoval(const char *name) {
    __block int result = agentSecurityCredentialDialogError;
    runCredentialDialog(^{
        NSString *credentialName = [NSString stringWithUTF8String:name];
        if (!NSApp || !credentialName) {
            return;
        }
        NSAlert *alert = credentialAlert([NSString stringWithFormat:@"Remove credential %@?", credentialName],
            @"Remove this credential from the default macOS Keychain.", @"Remove Credential");
        alert.alertStyle = NSAlertStyleWarning;
        result = [alert runModal] == NSAlertSecondButtonReturn ? 1 : agentSecurityCredentialCanceled;
    });
    return result;
}
