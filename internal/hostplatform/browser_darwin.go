package hostplatform

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// SZOMB is the Darwin process state for a zombie.
const processZombie = 5

func ProcessCreated(pid int) int64 {
	if pid <= 0 {
		return 0
	}
	info, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || info.Proc.P_pid != int32(pid) || info.Proc.P_stat == processZombie {
		return 0
	}
	return info.Proc.P_starttime.Sec*1000000 + int64(info.Proc.P_starttime.Usec)
}

func ProcessRunning(pid int, created int64) bool {
	observed := ProcessCreated(pid)
	return observed != 0 && (created == 0 || observed == created)
}
func FindBrowser() (string, error) {
	home, _ := os.UserHomeDir()
	for _, root := range []string{"/Applications", filepath.Join(home, "Applications")} {
		for _, app := range []string{"Google Chrome", "Chromium", "Microsoft Edge"} {
			if path, err := exec.LookPath(filepath.Join(root, app+".app", "Contents", "MacOS", app)); err == nil {
				return path, nil
			}
		}
	}
	return "", errors.New("Install a Chromium-family browser on this host")
}
