//go:build linux && cgo && linuxdesktop

package main

import (
	"errors"
	"harness/internal/hostplatform"
	"harness/internal/notifications"
	"os/exec"
	"sync"
)

type desktopNotifier struct{}

var linuxNoticeSelection struct {
	sync.RWMutex
	chat string
}

func (desktopNotifier) Select(chat string) {
	linuxNoticeSelection.Lock()
	linuxNoticeSelection.chat = chat
	linuxNoticeSelection.Unlock()
}
func (desktopNotifier) Viewing(chat string) bool {
	linuxNoticeSelection.RLock()
	selected := linuxNoticeSelection.chat
	linuxNoticeSelection.RUnlock()
	return selected == chat && hostplatform.NativeWindowActive()
}
func (n desktopNotifier) Attending(chat string) bool { return n.Viewing(chat) }
func (desktopNotifier) Show(notice notifications.DesktopNotice) error {
	if !hostWindowMode {
		return errors.New("desktop notifications require the desktop window")
	}
	program, err := exec.LookPath("notify-send")
	if err != nil {
		return errors.New("install libnotify-bin to use desktop notifications")
	}
	return exec.Command(program, "--app-name=Agent_b", "--icon=agentb", "--", notice.Title, notice.Body).Run()
}
