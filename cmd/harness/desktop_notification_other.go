//go:build !windows && (!linux || !cgo || !linuxdesktop) && (!darwin || !cgo || !macdesktop)

package main

import (
	"errors"
	"harness/internal/notifications"
)

type desktopNotifier struct{}

func (desktopNotifier) Select(string)       {}
func (desktopNotifier) Viewing(string) bool { return false }
func (desktopNotifier) Show(notifications.DesktopNotice) error {
	return errors.New("desktop notifications require Windows")
}

func (desktopNotifier) Attending(string) bool { return false }
