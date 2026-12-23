//go:build cgo && ((linux && linuxdesktop) || (darwin && macdesktop))

package main

import (
	"errors"
	"harness/internal/hostplatform"
	"harness/internal/notifications"

	"sync"
)

type desktopNotifier struct{}

var nativeNoticeSelection struct {
	sync.RWMutex
	chat string
}

func (desktopNotifier) Select(chat string) {
	nativeNoticeSelection.Lock()
	nativeNoticeSelection.chat = chat
	nativeNoticeSelection.Unlock()
}
func (desktopNotifier) Viewing(chat string) bool {
	nativeNoticeSelection.RLock()
	selected := nativeNoticeSelection.chat
	nativeNoticeSelection.RUnlock()
	return selected == chat && hostplatform.NativeWindowActive()
}
func (n desktopNotifier) Attending(chat string) bool { return n.Viewing(chat) }
func (desktopNotifier) Show(notice notifications.DesktopNotice) error {
	if !hostWindowMode {
		return errors.New("desktop notifications require the desktop window")
	}
	return hostplatform.ShowNativeNotification(notice.Title, notice.Body)
}
