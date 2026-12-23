//go:build cgo && ((linux && linuxdesktop) || (darwin && macdesktop))

package main

import (
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func desktopSocket(dataRoot string) string { return filepath.Join(dataRoot, ".desktop.sock") }

func activateExistingInstance(dataRoot, _ string) (int, bool) {
	connection, err := net.DialTimeout("unix", desktopSocket(dataRoot), time.Second)
	if err != nil {
		return 0, false
	}
	defer connection.Close()
	_ = connection.SetReadDeadline(time.Now().Add(time.Second))
	raw, err := io.ReadAll(io.LimitReader(connection, 32))
	pid, parseErr := strconv.Atoi(strings.TrimSpace(string(raw)))
	return pid, err == nil && parseErr == nil && pid > 0 && processRunning(pid, 0)
}

func watchActivation(_ string, activate func()) {
	path := desktopSocket(hostWindowDataRoot)
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSocket != 0 {
		if connection, dialErr := net.DialTimeout("unix", path, time.Second); dialErr == nil {
			connection.Close()
			return
		}
		if err := os.Remove(path); err != nil {
			log.Print("desktop activation: stale socket could not be removed")
			return
		}
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		log.Print("desktop activation: socket unavailable")
		return
	}
	if err := os.Chmod(path, 0600); err != nil {
		listener.Close()
		log.Print("desktop activation: private socket unavailable")
		return
	}
	go func() {
		defer listener.Close()
		for {
			connection, err := listener.AcceptUnix()
			if err != nil {
				return
			}
			activate()
			_ = connection.SetWriteDeadline(time.Now().Add(time.Second))
			_, _ = fmt.Fprintln(connection, os.Getpid())
			connection.Close()
		}
	}()
}
