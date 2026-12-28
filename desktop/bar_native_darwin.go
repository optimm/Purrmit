//go:build darwin && desktop && production

package main

/*
#cgo CFLAGS: -fobjc-arc
#cgo LDFLAGS: -framework AppKit -framework UserNotifications

void agentSecurityPrepareNotifications(void);
void agentSecurityInstallMenu(void);
void agentSecurityUpdateMenu(int connected, int count);
void agentSecurityNotifyApproval(void);
void agentSecurityRemoveMenu(void);
*/
import "C"

import "sync/atomic"

type menuActions struct {
	review func()
	quit   func()
	hidden func()
}

var activeMenuActions atomic.Pointer[menuActions]

// prepareMenuNotifications registers the notification delegate before AppKit launches.
func prepareMenuNotifications() {
	C.agentSecurityPrepareNotifications()
}

func installMenu(review, quit, hidden func()) {
	if activeMenuActions.CompareAndSwap(nil, &menuActions{review: review, quit: quit, hidden: hidden}) {
		C.agentSecurityInstallMenu()
	}
}

func updateMenu(connected bool, count int) {
	var online C.int
	if connected {
		online = 1
	}
	C.agentSecurityUpdateMenu(online, C.int(min(max(count, 0), 10)))
}

func notifyApproval() {
	C.agentSecurityNotifyApproval()
}

func removeMenu() {
	activeMenuActions.Store(nil)
	C.agentSecurityRemoveMenu()
}

// Wails queues frontend events through an Objective-C entry point that releases
// its script explicitly. Invoke the callback outside the AppKit autorelease pool.
func runOutsideCocoa(action func()) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		action()
	}()
	<-done
}

//export agentSecurityReviewApprovals
func agentSecurityReviewApprovals() {
	if actions := activeMenuActions.Load(); actions != nil && actions.review != nil {
		runOutsideCocoa(actions.review)
	}
}

//export agentSecurityQuitFromMenu
func agentSecurityQuitFromMenu() {
	if actions := activeMenuActions.Load(); actions != nil && actions.quit != nil {
		actions.quit()
	}
}

//export agentSecurityWindowHidden
func agentSecurityWindowHidden() {
	if actions := activeMenuActions.Load(); actions != nil && actions.hidden != nil {
		runOutsideCocoa(actions.hidden)
	}
}
