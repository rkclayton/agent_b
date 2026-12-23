//go:build linux && cgo && linuxdesktop

package hostplatform

import (
	"errors"
	"os/exec"
)

func ShowNativeNotification(title, body string) error {
	program, err := exec.LookPath("notify-send")
	if err != nil {
		return errors.New("install libnotify-bin to use desktop notifications")
	}
	return exec.Command(program, "--app-name=Agent_b", "--icon=agentb", "--", title, body).Run()
}
