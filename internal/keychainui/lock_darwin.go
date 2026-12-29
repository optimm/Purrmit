//go:build darwin && cgo

// Package keychainui coordinates access to the process-wide Keychain UI setting.
package keychainui

import "sync"

// Mutex guards operations that temporarily disable Keychain user interaction.
var Mutex sync.Mutex
