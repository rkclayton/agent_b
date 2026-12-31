//go:build windows

package main

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

func TestBrowserFallbackAfterThreeFailedStartsKeepsServing(t *testing.T) {
	opened, root := stubHostWindow(t, true, 3)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	defer server.Close()
	original := hostWindowBrowser
	defer func() { hostWindowBrowser = original }()
	var launches int
	hostWindowBrowser = func(address string) error {
		launches++
		if address != server.URL+"/chat" {
			t.Fatalf("unexpected fallback URL")
		}
		response, err := http.Get(address)
		if err != nil {
			return err
		}
		defer response.Body.Close()
		if response.StatusCode != http.StatusNoContent {
			return fmt.Errorf("unexpected response %d", response.StatusCode)
		}
		return nil
	}
	if openHostWindow(server.URL+"/chat", root) {
		t.Fatal("failed startup requested server shutdown")
	}
	lines := launcherLines(t, root)
	if launches != 1 || !strings.Contains(lines, "could not open after 3 attempts") || !strings.Contains(lines, "opened in browser") {
		t.Fatalf("browser launches=%d log=%s", launches, lines)
	}
	// The same server can still answer a subsequent window request.
	if !openHostWindow(server.URL+"/chat", root) {
		t.Fatal("next launch did not open")
	}
	waitOpened(t, opened)
}

func TestHostWindowQuitBeforeReadyIsAnError(t *testing.T) {
	defer privateDialogDesktop(t, fmt.Sprintf("agentb-early-%d", os.Getpid()))()
	defer discardThreadQuitMessages()
	window := &hostWindow{ready: make(chan error, 1)}
	procPostQuitMessage.Call(0)
	if err := window.pump(); !errors.Is(err, errWindowNotReady) {
		t.Fatalf("early quit: %v", err)
	}
}

// The controller creates its own threads. Moving only the test thread to a
// private desktop leaves those threads on a different desktop (E_INVALIDARG).
func runOnRetryDesktop(t *testing.T) {
	t.Helper()
	name := fmt.Sprintf("agentb-retry-%d", os.Getpid())
	desktopName, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		t.Fatal(err)
	}
	desktop, _, err := user32.NewProc("CreateDesktopW").Call(uintptr(unsafe.Pointer(desktopName)), 0, 0, 0, 0x01ff, 0)
	if desktop == 0 {
		t.Fatal(err)
	}
	defer user32.NewProc("CloseDesktop").Call(desktop)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	t.Setenv("AGENTB_RETRY_DESKTOP", name)
	command, _ := syscall.UTF16PtrFromString(syscall.EscapeArg(exe) + " -test.run=^" + t.Name() + "$ -test.timeout=45s")
	cwd, _ := syscall.UTF16PtrFromString(root)
	startup := syscall.StartupInfo{Desktop: desktopName, Flags: syscall.STARTF_USESHOWWINDOW, ShowWindow: syscall.SW_HIDE}
	startup.Cb = uint32(unsafe.Sizeof(startup))
	var process syscall.ProcessInformation
	// TestMain binds children to the suite's lifetime job.
	if err := syscall.CreateProcess(nil, command, nil, nil, false, 0x08000000, nil, cwd, &startup, &process); err != nil {
		t.Fatal(err)
	}
	syscall.CloseHandle(process.Thread)
	defer syscall.CloseHandle(process.Process)
	if state, err := syscall.WaitForSingleObject(process.Process, 55000); err != nil || state != syscall.WAIT_OBJECT_0 {
		syscall.TerminateProcess(process.Process, 1)
		syscall.WaitForSingleObject(process.Process, 5000)
		t.Fatalf("private retry window wait %d: %v", state, err)
	}
	var exit uint32
	result, readErr := os.ReadFile(filepath.Join(root, "retry.log"))
	if err := syscall.GetExitCodeProcess(process.Process, &exit); err != nil || exit != 0 || readErr != nil {
		t.Fatalf("private retry exit=%d error=%v log=%v\n%s", exit, err, readErr, result)
	}
	t.Log(string(result))
}

// Only the first controller callback is forced. The two windows, COM
// environments, message pump and second controller are the installed path.
func TestHostWindowRetriesBusyControllerOnSameThread(t *testing.T) {
	if _, err := hostWindowAvailable(); err != nil {
		t.Skipf("integration requires the release WebView2 loader and runtime: %v", err)
	}
	name := os.Getenv("AGENTB_RETRY_DESKTOP")
	if name == "" {
		runOnRetryDesktop(t)
		return
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	desktop, _, _ := user32.NewProc("GetThreadDesktop").Call(uintptr(windowsCurrentThreadID()))
	if !strings.HasPrefix(name, "agentb-retry-") || userObjectName(desktop) != name {
		t.Fatal("missing private desktop")
	}
	output, err := os.Create("retry.log")
	if err != nil {
		t.Fatal(err)
	}
	defer output.Close()
	defer log.SetOutput(log.Writer())
	log.SetOutput(output)
	dir := t.TempDir()
	original, root, profile := createHostController, hostWindowDataRoot, hostWindowUserData
	defer func() { createHostController, hostWindowDataRoot, hostWindowUserData = original, root, profile }()
	hostWindowDataRoot, hostWindowUserData = dir, filepath.Join(dir, "webview2")
	var attempts int
	var navigated atomic.Bool
	createHostController = func(environment unsafe.Pointer, hwnd uintptr, handler *comHandler) uintptr {
		attempts++
		if attempts == 1 {
			// Deliver a posted completion during DispatchMessage, as opposed to
			// a synchronous notification while GetMessage is still running.
			timer := syscall.NewCallback(func(window, message, id, tick uintptr) uintptr {
				user32.NewProc("KillTimer").Call(window, id)
				syscall.SyscallN(handler.vtable[3], handler.pointer(), 0x800700AA, 0)
				return 0
			})
			user32.NewProc("SetTimer").Call(hwnd, 1, 10, timer)
			return 0
		}
		return original(environment, hwnd, handler)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, "ready")
		if navigated.CompareAndSwap(false, true) {
			requestHostWindowAction("close-now", "")
		}
	}))
	defer server.Close()
	timeout := time.AfterFunc(25*time.Second, func() { requestHostWindowAction("close-now", "") })
	defer timeout.Stop()
	closed := openHostWindow(server.URL, dir)
	lines := launcherLines(t, dir)
	log.Printf("closed=%v navigated=%v controller calls=%d", closed, navigated.Load(), attempts)
	if !closed || !navigated.Load() || attempts != 2 || !strings.Contains(lines, "0x800700AA") || !strings.Contains(lines, "host window: opened") {
		t.Fatalf("closed=%v navigated=%v controller calls=%d log=%s", closed, navigated.Load(), attempts, lines)
	}
}
