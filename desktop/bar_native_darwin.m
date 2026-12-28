//go:build darwin && desktop && production

#import <AppKit/AppKit.h>
#import <UserNotifications/UserNotifications.h>
#import "_cgo_export.h"

static NSString *const NotificationOptInKey = @"ApprovalNotificationsEnabled";

enum {
    ConnectionItemTag = 1,
    NotificationStateItemTag,
    NotificationToggleItemTag,
};

static void onMainQueue(dispatch_block_t work) {
    dispatch_block_t run = ^{
        @autoreleasepool {
            work();
        }
    };
    if (NSThread.isMainThread) {
        run();
    } else {
        dispatch_async(dispatch_get_main_queue(), run);
    }
}

@interface AgentSecurityStatusMenu : NSObject <NSMenuDelegate, UNUserNotificationCenterDelegate>
- (void)install;
- (void)updateConnection:(BOOL)connected pendingCount:(int)pendingCount;
- (void)notifyApproval;
- (void)remove;
@end

@implementation AgentSecurityStatusMenu {
    NSStatusItem *_item;
    NSMenuItem *_accessItem;
    BOOL _connected;
    int _pendingCount;

    UNUserNotificationCenter *_notifications;
    NSString *_notificationIdentifier;
    BOOL _optedIn;
    BOOL _requestingPermission;
    UNAuthorizationStatus _authorization;
    BOOL _systemAlertsEnabled;
    NSUInteger _notificationGeneration;
    BOOL _stopped;
}

- (instancetype)init {
    self = [super init];
    if (self && [NSBundle.mainBundle.bundleURL.pathExtension isEqualToString:@"app"] &&
        NSBundle.mainBundle.bundleIdentifier.length > 0) {
        _notifications = UNUserNotificationCenter.currentNotificationCenter;
        _notifications.delegate = self;
        // A notification handed to another process with this bundle identifier is stale there.
        _notificationIdentifier = NSUUID.UUID.UUIDString;
        _optedIn = [NSUserDefaults.standardUserDefaults boolForKey:NotificationOptInKey];
    }
    return self;
}

- (NSMenuItem *)menuItem:(NSString *)title action:(SEL)action {
    NSMenuItem *item = [[NSMenuItem alloc] initWithTitle:title action:action keyEquivalent:@""];
    item.target = self;
    item.enabled = action != NULL;
    return item;
}

- (NSMenu *)accessMenu {
    NSMenu *menu = [[NSMenu alloc] initWithTitle:@"Access"];
    menu.autoenablesItems = NO;
    menu.delegate = self;
    NSMenuItem *connectionItem = [self menuItem:@"" action:NULL];
    connectionItem.tag = ConnectionItemTag;
    [menu addItem:connectionItem];
    [menu addItem:[self menuItem:@"Review approvals" action:@selector(reviewApprovals:)]];
    [menu addItem:NSMenuItem.separatorItem];
    NSMenuItem *notificationStateItem = [self menuItem:@"" action:NULL];
    notificationStateItem.tag = NotificationStateItemTag;
    [menu addItem:notificationStateItem];
    NSMenuItem *notificationToggleItem = [self menuItem:@"" action:@selector(toggleNotifications:)];
    notificationToggleItem.tag = NotificationToggleItemTag;
    [menu addItem:notificationToggleItem];
    [menu addItem:NSMenuItem.separatorItem];
    [menu addItem:[self menuItem:@"Quit" action:@selector(quit:)]];
    return menu;
}

- (void)install {
    if (_item || _accessItem || _stopped) {
        return;
    }

    _item = [NSStatusBar.systemStatusBar statusItemWithLength:NSVariableStatusItemLength];
    NSStatusBarButton *button = _item.button;
    if (@available(macOS 11.0, *)) {
        button.image = [NSImage imageWithSystemSymbolName:@"shield" accessibilityDescription:nil];
    }
    if (!button.image) {
        button.image = [NSImage imageNamed:NSImageNameLockLockedTemplate];
    }
    button.imagePosition = NSImageLeft;
    _item.menu = [self accessMenu];

    NSMenu *mainMenu = NSApp.mainMenu;
    if (mainMenu) {
        _accessItem = [self menuItem:@"Access" action:NULL];
        _accessItem.enabled = YES;
        _accessItem.submenu = [self accessMenu];
        NSInteger editIndex = [mainMenu indexOfItemWithTitle:@"Edit"];
        NSInteger position = editIndex < 0 ? mainMenu.numberOfItems : editIndex + 1;
        [mainMenu insertItem:_accessItem atIndex:position];
    }

    [self refreshCount];
    [self refreshNotificationItems];
    [self refreshNotificationSettings];

    NSWindow *mainWindow = NSApp.mainWindow ?: NSApp.keyWindow;
    NSNotificationCenter *events = NSNotificationCenter.defaultCenter;
    [events addObserver:self selector:@selector(windowHidden:) name:NSApplicationDidHideNotification object:NSApp];
    [events addObserver:self selector:@selector(windowHidden:) name:NSWindowDidMiniaturizeNotification object:mainWindow];
}

- (void)updateConnection:(BOOL)connected pendingCount:(int)pendingCount {
    if (_connected == connected && _pendingCount == pendingCount) {
        return;
    }
    _connected = connected;
    _pendingCount = pendingCount;
    if (!_connected || _pendingCount == 0) {
        [self clearApprovalNotification];
    }
    [self refreshCount];
}

- (void)refreshCount {
    NSString *count = _pendingCount >= 10 ? @"10+" : [NSString stringWithFormat:@"%d", _pendingCount];
    NSString *description = @"Disconnected from broker";
    if (_connected) {
        NSString *approvals = _pendingCount == 1 ? @"pending approval" : @"pending approvals";
        description = [NSString stringWithFormat:@"%@ %@", count, approvals];
    }
    [_item.menu itemWithTag:ConnectionItemTag].title = description;
    [_accessItem.submenu itemWithTag:ConnectionItemTag].title = description;
    _item.button.title = _connected ? count : @"!";
    NSString *accessibilityLabel = [@"Agent Security, " stringByAppendingString:description];
    _item.button.toolTip = accessibilityLabel;
    [_item.button setAccessibilityLabel:accessibilityLabel];
}

- (void)reviewApprovals:(id)sender {
    [self clearApprovalNotification];
    agentSecurityReviewApprovals();
}

- (void)quit:(id)sender {
    agentSecurityQuitFromMenu();
}

- (void)windowHidden:(NSNotification *)notification {
    dispatch_async(dispatch_get_main_queue(), ^{
        if (!self->_stopped) {
            agentSecurityWindowHidden();
        }
    });
}

- (void)menuWillOpen:(NSMenu *)menu {
    [self refreshNotificationSettings];
}

static BOOL systemAllowsAlerts(UNNotificationSettings *settings) {
    return settings.authorizationStatus == UNAuthorizationStatusAuthorized &&
        (settings.alertSetting == UNNotificationSettingEnabled ||
         settings.notificationCenterSetting == UNNotificationSettingEnabled);
}

- (void)refreshNotificationSettings {
    [_notifications getNotificationSettingsWithCompletionHandler:^(UNNotificationSettings *settings) {
        onMainQueue(^{
            if (!self->_stopped) {
                self->_authorization = settings.authorizationStatus;
                self->_systemAlertsEnabled = systemAllowsAlerts(settings);
                [self refreshNotificationItems];
            }
        });
    }];
}

- (void)refreshNotificationItems {
    NSString *state;
    if (!_notifications) {
        state = @"Notifications unavailable";
    } else if (_requestingPermission) {
        state = @"Waiting for notification permission…";
    } else if (_authorization == UNAuthorizationStatusDenied) {
        state = @"Notifications denied in System Settings";
    } else if (_authorization == UNAuthorizationStatusAuthorized && !_systemAlertsEnabled) {
        state = @"Notifications disabled in System Settings";
    } else if (_optedIn && _systemAlertsEnabled) {
        state = @"Notifications enabled";
    } else {
        state = @"Notifications off";
    }

    [self updateNotificationItemsInMenu:_item.menu state:state];
    [self updateNotificationItemsInMenu:_accessItem.submenu state:state];
}

- (void)updateNotificationItemsInMenu:(NSMenu *)menu state:(NSString *)state {
    [menu itemWithTag:NotificationStateItemTag].title = state;
    NSMenuItem *toggle = [menu itemWithTag:NotificationToggleItemTag];
    toggle.title = _optedIn ? @"Disable notifications" : @"Enable notifications…";
    toggle.hidden = !_notifications;
    toggle.enabled = !_requestingPermission &&
        (_optedIn || _authorization != UNAuthorizationStatusDenied);
}

- (void)toggleNotifications:(id)sender {
    if (_optedIn) {
        _optedIn = NO;
        [NSUserDefaults.standardUserDefaults setBool:NO forKey:NotificationOptInKey];
        [self clearApprovalNotification];
        [self refreshNotificationItems];
        return;
    }
    if (_requestingPermission || _authorization == UNAuthorizationStatusDenied) {
        return;
    }
    _requestingPermission = YES;
    [self refreshNotificationItems];
    [_notifications requestAuthorizationWithOptions:UNAuthorizationOptionAlert completionHandler:^(BOOL granted, NSError *error) {
        onMainQueue(^{
            if (self->_stopped) {
                return;
            }
            self->_requestingPermission = NO;
            self->_optedIn = granted && !error;
            [NSUserDefaults.standardUserDefaults setBool:self->_optedIn forKey:NotificationOptInKey];
            [self refreshNotificationItems];
            [self refreshNotificationSettings];
        });
    }];
}

- (void)notifyApproval {
    if (!_optedIn || !_connected || _pendingCount == 0) {
        return;
    }
    NSUInteger generation = _notificationGeneration;
    [_notifications getNotificationSettingsWithCompletionHandler:^(UNNotificationSettings *settings) {
        onMainQueue(^{
            if (self->_stopped || generation != self->_notificationGeneration || !systemAllowsAlerts(settings)) {
                return;
            }
            UNMutableNotificationContent *content = [UNMutableNotificationContent new];
            content.title = @"Agent Security";
            content.body = @"An approval is waiting for review.";
            UNNotificationRequest *request = [UNNotificationRequest requestWithIdentifier:self->_notificationIdentifier
                                                                                  content:content trigger:nil];
            [self->_notifications addNotificationRequest:request withCompletionHandler:nil];
        });
    }];
}

- (void)clearApprovalNotification {
    _notificationGeneration++;
    if (_notificationIdentifier) {
        NSArray<NSString *> *identifiers = @[_notificationIdentifier];
        [_notifications removePendingNotificationRequestsWithIdentifiers:identifiers];
        [_notifications removeDeliveredNotificationsWithIdentifiers:identifiers];
    }
}

- (void)userNotificationCenter:(UNUserNotificationCenter *)center
       willPresentNotification:(UNNotification *)notification
         withCompletionHandler:(void (^)(UNNotificationPresentationOptions))completionHandler {
    onMainQueue(^{
        BOOL present = !self->_stopped && self->_optedIn && self->_connected && self->_pendingCount > 0 &&
            [notification.request.identifier isEqualToString:self->_notificationIdentifier];
        if (present) {
            completionHandler(UNNotificationPresentationOptionList | UNNotificationPresentationOptionBanner);
        } else {
            completionHandler(UNNotificationPresentationOptionNone);
        }
    });
}

- (void)userNotificationCenter:(UNUserNotificationCenter *)center
 didReceiveNotificationResponse:(UNNotificationResponse *)response
         withCompletionHandler:(void (^)(void))completionHandler {
    onMainQueue(^{
        if (!self->_stopped && self->_item &&
            [response.actionIdentifier isEqualToString:UNNotificationDefaultActionIdentifier] &&
            [response.notification.request.identifier isEqualToString:self->_notificationIdentifier]) {
            [self reviewApprovals:nil];
        }
        completionHandler();
    });
}

- (void)remove {
    _stopped = YES;
    [self clearApprovalNotification];
    if (_notifications.delegate == self) {
        _notifications.delegate = nil;
    }
    [NSNotificationCenter.defaultCenter removeObserver:self];
    if (_accessItem) {
        [_accessItem.menu removeItem:_accessItem];
        _accessItem = nil;
    }
    if (_item) {
        [NSStatusBar.systemStatusBar removeStatusItem:_item];
        _item = nil;
    }
}

@end

// Only the main thread accesses Cocoa objects and UI state.
static AgentSecurityStatusMenu *statusMenu;
static BOOL stopped;

void agentSecurityPrepareNotifications(void) {
    onMainQueue(^{
        if (!statusMenu && !stopped) {
            statusMenu = [AgentSecurityStatusMenu new];
        }
    });
}

void agentSecurityInstallMenu(void) {
    onMainQueue(^{
        agentSecurityPrepareNotifications();
        [statusMenu install];
    });
}

void agentSecurityUpdateMenu(int connected, int count) {
    onMainQueue(^{
        [statusMenu updateConnection:connected != 0 pendingCount:count];
    });
}

void agentSecurityNotifyApproval(void) {
    onMainQueue(^{
        [statusMenu notifyApproval];
    });
}

void agentSecurityRemoveMenu(void) {
    onMainQueue(^{
        stopped = YES;
        [statusMenu remove];
        statusMenu = nil;
    });
}
