//go:build windows

package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"harness/internal/config"
	"harness/internal/quietproc"
)

// item 3ce: a test binary copied under another name still leaves nothing running.
func TestATestRunLeavesNoProcessBehind3ce(t *testing.T) {
	if startsHelpers {
		t.Fatal("a test run would start detached browser helpers")
	}
	body, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	renamed := filepath.Join(t.TempDir(), "harness.exe")
	if err := os.WriteFile(renamed, body, 0o700); err != nil {
		t.Fatal(err)
	}
	run := quietproc.Quiet(exec.Command(renamed))
	run.Env = append(os.Environ(), "AGENTB_LEAVE_CHILD=1")
	output, err := run.Output()
	pid, parseErr := strconv.Atoi(string(output))
	if err != nil || parseErr != nil {
		t.Fatalf("stand-in run: %v %q", err, output)
	}
	created := processCreated(pid)
	for end := time.Now().Add(5 * time.Second); created != 0 && processRunning(pid, created); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("process %d outlived the test run that started it", pid)
		}
	}
}

func TestNativeListenerOwnershipAtFullBound2yx(t *testing.T) {
	table := make([]byte, 1<<20)
	count := (len(table) - 4) / 24
	binary.LittleEndian.PutUint32(table, uint32(count))
	row := table[4+(count-1)*24:]
	binary.LittleEndian.PutUint32(row, 2)
	copy(row[4:8], []byte{127, 0, 0, 1})
	binary.BigEndian.PutUint16(row[8:10], 12345)
	binary.LittleEndian.PutUint32(row[20:24], 42)
	started := time.Now()
	if got := nativeListenerPID(table, [4]byte{127, 0, 0, 1}, 12345); got != 42 {
		t.Fatalf("listener PID=%d", got)
	}
	t.Logf("full bound: bytes=%d rows=%d elapsed=%s", len(table), count, time.Since(started))
	if nativeListenerPID(table, [4]byte{127, 0, 0, 2}, 12345) != 0 || nativeListenerPID(table, [4]byte{127, 0, 0, 1}, 12346) != 0 {
		t.Fatal("different endpoint accepted")
	}
	if nativeListenerPID(table[:len(table)-24], [4]byte{127, 0, 0, 1}, 12345) != 0 {
		t.Fatal("truncated table accepted")
	}
}

func TestShutdownErrorIsAStopDetailNotAStartupFailure2xx(t *testing.T) {
	previous := shutdownHTTPServer
	shutdownHTTPServer = func(*http.Server, context.Context) error { return errors.New("stand-in shutdown failure") }
	t.Cleanup(func() { shutdownHTTPServer = previous })
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := probe.Addr().String()
	_ = probe.Close()
	root := t.TempDir()
	cfg := config.Defaults(root)
	cfg.Listen = address
	served := make(chan error, 1)
	go func() {
		served <- serve(&cfg, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}), newLifetime(root, time.Now), root, "")
	}()
	var event uintptr
	for deadline := time.Now().Add(5 * time.Second); event == 0 && time.Now().Before(deadline); {
		name, _ := syscall.UTF16PtrFromString(stopEventName(root, os.Getpid()))
		event, _, _ = procOpenEvent.Call(0x0002, 0, uintptr(unsafe.Pointer(name)))
		if event == 0 {
			time.Sleep(10 * time.Millisecond)
		}
	}
	if event == 0 {
		t.Fatal("stop event was not created")
	}
	defer syscall.CloseHandle(syscall.Handle(event))
	procSetEvent.Call(event)
	if err := <-served; err != nil {
		t.Fatalf("a stop error escaped to main: %v", err)
	}
	logBytes, err := os.ReadFile(filepath.Join(root, "logs", launcherLogName))
	if err != nil {
		t.Fatal(err)
	}
	logText := string(logBytes)
	if strings.Count(logText, "\n") != 1 || !strings.Contains(logText, "cause=installer; asked to close (the installer's graceful stop); shutdown error: stand-in shutdown failure") {
		t.Fatalf("launcher log = %q", logText)
	}
	if strings.Contains(logText, "startup error") {
		t.Fatalf("a stop was reported as startup failure: %q", logText)
	}
}

func TestCloseRequestEndsOpenResponsesWithinFiveSeconds2xx(t *testing.T) {
	for _, testCase := range []struct {
		name        string
		path        string
		contentType string
	}{
		{name: "event stream", path: "/api/events", contentType: "text/event-stream"},
		{name: "mid request", path: "/mid-request", contentType: "text/plain"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			probe, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			address := probe.Addr().String()
			_ = probe.Close()
			started := make(chan struct{})
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != testCase.path {
					http.NotFound(w, r)
					return
				}
				w.Header().Set("Content-Type", testCase.contentType)
				w.WriteHeader(http.StatusOK)
				w.(http.Flusher).Flush()
				close(started)
				<-r.Context().Done()
			})
			root := t.TempDir()
			cfg := config.Defaults(root)
			cfg.Listen = address
			served := make(chan error, 1)
			go func() { served <- serve(&cfg, handler, newLifetime(root, time.Now), root, "") }()
			var response *http.Response
			for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
				response, err = http.Get("http://" + address + testCase.path)
				if err == nil {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			<-started
			name, _ := syscall.UTF16PtrFromString(stopEventName(root, os.Getpid()))
			event, _, openErr := procOpenEvent.Call(0x0002, 0, uintptr(unsafe.Pointer(name)))
			if event == 0 {
				t.Fatalf("open stop event: %v", openErr)
			}
			defer syscall.CloseHandle(syscall.Handle(event))
			began := time.Now()
			if ok, _, setErr := procSetEvent.Call(event); ok == 0 {
				t.Fatalf("set stop event: %v", setErr)
			}
			if err := <-served; err != nil {
				t.Fatalf("serve returned a stop-path error after %s: %v", time.Since(began), err)
			}
			if elapsed := time.Since(began); elapsed >= 5*time.Second {
				t.Fatalf("close took %s with %s open", elapsed, testCase.name)
			}
		})
	}
}

func TestStopEventNameIncludesCanonicalApplicationRoot(t *testing.T) {
	const want = `Local\Agent_b-stop-4000a646ff6e06e3c2c7b712-1234`
	if got := stopEventName(`C:\Program Files\Agent_b`, 1234); got != want {
		t.Fatalf("stop event name = %q, want %q", got, want)
	}
	if got := stopEventName(`c:\program files\agent_b\.`, 1234); got != want {
		t.Fatalf("equivalent root name = %q, want %q", got, want)
	}
}

func TestSessionEndIsRecordedBeforeWindowsEndsTheProcess(t *testing.T) {
	root := t.TempDir()
	life := newLifetime(root, time.Now)
	life.begin()
	if _, err := os.Stat(life.markerPath); err != nil {
		t.Fatalf("run marker: %v", err)
	}
	closes := make(chan struct{}, 1)
	existingWindows := sessionEndWindowSet()
	watchSessionEnd(root, life.stopped, func() { closes <- struct{}{} })
	readyAt := time.Now()

	sendMessage := user32.NewProc("SendMessageW")
	hwnd := newSessionEndWindow(existingWindows)
	if hwnd == 0 {
		t.Fatal("the session-end window was never created")
	}
	// Item 2eq: nothing that can merely address the window stops production or
	// writes a session-end line. WM_CLOSE is ignored; a posted session end is
	// not Windows'.
	postMessage := user32.NewProc("PostMessageW")
	sendMessage.Call(hwnd, wmClose, 0, 0)
	postMessage.Call(hwnd, wmQueryEndSession, 0, endSessionLogoff)
	postMessage.Call(hwnd, wmEndSession, 1, endSessionLogoff)
	select {
	case <-closes:
		t.Fatal("WM_CLOSE was acted on")
	case <-time.After(500 * time.Millisecond):
	}
	if data, _ := os.ReadFile(filepath.Join(root, "logs", launcherLogName)); len(data) != 0 {
		t.Fatalf("a posted session end was recorded: %q", data)
	}
	// The graceful stop's own channel.
	openEvent := syscall.NewLazyDLL("kernel32.dll").NewProc("OpenEventW")
	wrongName, _ := syscall.UTF16PtrFromString(stopEventName(filepath.Join(root, "other-install"), os.Getpid()))
	wrongEvent, _, _ := openEvent.Call(0x0002 /* EVENT_MODIFY_STATE */, 0, uintptr(unsafe.Pointer(wrongName)))
	if wrongEvent != 0 {
		syscall.CloseHandle(syscall.Handle(wrongEvent))
		t.Fatal("a different application root opened this process's stop event")
	}
	eventName, _ := syscall.UTF16PtrFromString(stopEventName(root, os.Getpid()))
	event, _, openErr := openEvent.Call(0x0002 /* EVENT_MODIFY_STATE */, 0, uintptr(unsafe.Pointer(eventName)))
	if event == 0 {
		t.Fatalf("the stop event does not exist: %v", openErr)
	}
	defer syscall.CloseHandle(syscall.Handle(event))
	stopScript, err := filepath.Abs(filepath.Join("..", "..", "scripts", "agentb-stop.ps1"))
	if err != nil {
		t.Fatal(err)
	}
	quote := func(value string) string { return "'" + strings.ReplaceAll(value, "'", "''") + "'" }
	powershell := filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	wrongCommand := ". " + quote(stopScript) + "; Request-AgentbGracefulStop -ApplicationRoot " + quote(filepath.Join(root, "other-install")) + " -ProcessId " + strconv.Itoa(os.Getpid())
	if output, err := exec.Command(powershell, "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", wrongCommand).CombinedOutput(); err == nil {
		t.Fatalf("a different application root signaled this process: %s", output)
	}
	select {
	case <-closes:
		t.Fatal("the wrong-root sender delivered a close request")
	default:
	}
	correctCommand := ". " + quote(stopScript) + "; Request-AgentbGracefulStop -ApplicationRoot " + quote(root) + " -ProcessId " + strconv.Itoa(os.Getpid()) + " -ProcessRecordsReason"
	if output, err := exec.Command(powershell, "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", correctCommand).CombinedOutput(); err != nil || !strings.Contains(string(output), "stop event") {
		t.Fatalf("the matching-root sender did not use the stop event: %v: %s", err, output)
	}
	select {
	case <-closes:
	case <-time.After(2 * time.Second):
		t.Fatal("the stop event was not delivered as a close request")
	}
	before := sessionEndWindowDiagnostics(hwnd, root, readyAt)
	answer, _, _ := sendMessage.Call(hwnd, wmQueryEndSession, 0, endSessionLogoff)
	t.Logf("session-end: before={%s} answer=%d", before, answer)
	if answer != 1 {
		t.Fatalf("WM_QUERYENDSESSION answered %d", answer)
	}
	sendMessage.Call(hwnd, wmEndSession, 1, endSessionLogoff)
	life.stopped("signal terminated") // the signal that can follow is not a second line

	data, err := os.ReadFile(filepath.Join(root, "logs", launcherLogName))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 1 || !strings.Contains(lines[0], "stopped: cause=session_end; the Windows session is logging off") {
		t.Fatalf("launcher log = %q", data)
	}
	var stopped runMarker
	if body, err := os.ReadFile(life.markerPath); err != nil || json.Unmarshal(body, &stopped) != nil || stopped.ExitCause != "session_end" {
		t.Fatalf("stopped marker = %+v, err=%v", stopped, err)
	}
}

func sessionEndWindowDiagnostics(hwnd uintptr, root string, readyAt time.Time) string {
	getClassName := user32.NewProc("GetClassNameW")
	className := make([]uint16, 256)
	classLength, _, _ := getClassName.Call(hwnd, uintptr(unsafe.Pointer(&className[0])), uintptr(len(className)))
	getOwner := user32.NewProc("GetWindowThreadProcessId")
	var ownerProcess uint32
	ownerThread, _, _ := getOwner.Call(hwnd, uintptr(unsafe.Pointer(&ownerProcess)))
	handle := syscall.Handle(hwnd)
	value, registered := sessionEndHandlers.Load(handle)
	thisWatcher := false
	if registered {
		handler := value.(*sessionEndHandler)
		thisWatcher = handler.root == root
	}
	table := make([]string, 0)
	sessionEndHandlers.Range(func(key, _ any) bool {
		table = append(table, fmt.Sprintf("0x%X", uintptr(key.(syscall.Handle))))
		return true
	})
	processIDToSessionID := syscall.NewLazyDLL("kernel32.dll").NewProc("ProcessIdToSessionId")
	var sessionID uint32
	processIDToSessionID.Call(uintptr(os.Getpid()), uintptr(unsafe.Pointer(&sessionID)))
	windowStation, _, _ := user32.NewProc("GetProcessWindowStation").Call()
	desktop, _, _ := user32.NewProc("GetThreadDesktop").Call(ownerThread)
	return fmt.Sprintf("handle=0x%X class=%q owner_thread=%d owner_process=%d registered=%t this_watcher=%t table=%s ready_to_message_ms=%d session=%d window_station=%q desktop=%q",
		hwnd, syscall.UTF16ToString(className[:classLength]), ownerThread, ownerProcess, registered, thisWatcher, strings.Join(table, ","), time.Since(readyAt).Milliseconds(), sessionID, userObjectName(windowStation), userObjectName(desktop))
}

func userObjectName(handle uintptr) string {
	if handle == 0 {
		return "unavailable"
	}
	getName := user32.NewProc("GetUserObjectInformationW")
	var needed uint32
	getName.Call(handle, 2, 0, 0, uintptr(unsafe.Pointer(&needed)))
	if needed == 0 {
		return "unavailable"
	}
	name := make([]uint16, (needed+1)/2)
	if ok, _, _ := getName.Call(handle, 2, uintptr(unsafe.Pointer(&name[0])), uintptr(needed), uintptr(unsafe.Pointer(&needed))); ok == 0 {
		return "unavailable"
	}
	return syscall.UTF16ToString(name)
}

func sessionEndWindowSet() map[syscall.Handle]bool {
	windows := make(map[syscall.Handle]bool)
	sessionEndHandlers.Range(func(key, _ any) bool {
		windows[key.(syscall.Handle)] = true
		return true
	})
	return windows
}

func newSessionEndWindow(existing map[syscall.Handle]bool) uintptr {
	var hwnd syscall.Handle
	for deadline := time.Now().Add(5 * time.Second); hwnd == 0 && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		sessionEndHandlers.Range(func(key, _ any) bool {
			candidate := key.(syscall.Handle)
			if !existing[candidate] {
				hwnd = candidate
				return false
			}
			return true
		})
	}
	return uintptr(hwnd)
}

func TestAnUnrecordedEndIsReportedAtTheNextStart(t *testing.T) {
	root := t.TempDir()
	child := exec.Command("cmd", "/c", "exit", "0")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	pid := child.Process.Pid
	created := processCreated(pid)
	_ = child.Wait()

	earlier := &lifetime{logPath: filepath.Join(root, "logs", launcherLogName), markerPath: filepath.Join(root, "agent_b-run.json"), pid: pid, created: created, now: time.Now}
	earlier.begin() // then the process is killed: no stopped()

	running := newLifetime(root, time.Now)
	running.begin() // a live marker for this very process is not stale
	running.begin()
	data, _ := os.ReadFile(running.logPath)
	if strings.Count(string(data), "ended without recording a reason") != 1 || !strings.Contains(string(data), "PID "+strconv.Itoa(pid)) {
		t.Fatalf("launcher log = %q", data)
	}
	if processRunning(os.Getpid(), processCreated(os.Getpid())) != true || processRunning(os.Getpid(), 1) != false {
		t.Fatal("processRunning must match the creation time, not only the PID")
	}
}

// Item 2hg (v1.3.0/W6): the guard window exists the moment watchSessionEnd
// returns. No polling here, deliberately -- the test above waits up to five
// seconds for the window, and that wait was the defect written down: while the
// window is merely "coming", the process's only top-level window is the console
// one a hidden start gives a console application, and a WM_CLOSE that reaches
// the console becomes CTRL_CLOSE_EVENT and then SIGTERM. Killing at 100, 300,
// 600 and 1200 ms ended the server 12 times out of 12 before this changed.
func TestTheSessionEndWindowExistsAsSoonAsTheWatchReturns(t *testing.T) {
	root := t.TempDir()
	life := newLifetime(root, time.Now)
	life.begin()
	watchSessionEnd(root, life.stopped, func() {})

	className, err := syscall.UTF16PtrFromString(sessionEndClassName)
	if err != nil {
		t.Fatalf("class name: %v", err)
	}
	hwnd, _, _ := user32.NewProc("FindWindowW").Call(uintptr(unsafe.Pointer(className)), 0)
	if hwnd == 0 {
		t.Fatal("watchSessionEnd returned before the guard window existed; a WM_CLOSE arriving now would reach the console window instead and stop the server")
	}
}

func TestSessionEndWatcherDiscardsAnInheritedQuitMessage2vw(t *testing.T) {
	root := t.TempDir()
	existingWindows := sessionEndWindowSet()
	watchSessionEnd(root, func(string) {}, func() {}, func() {
		var message windowMessage
		user32.NewProc("PeekMessageW").Call(uintptr(unsafe.Pointer(&message)), 0, 0, 0, 0)
		threadID, _, _ := syscall.NewLazyDLL("kernel32.dll").NewProc("GetCurrentThreadId").Call()
		user32.NewProc("PostThreadMessageW").Call(threadID, wmQuit, 0, 0)
	})
	time.Sleep(50 * time.Millisecond)
	hwnd := newSessionEndWindow(existingWindows)
	if facts := sessionEndWindowDiagnostics(hwnd, root, time.Now()); strings.Contains(facts, `class=""`) {
		t.Fatalf("watcher exited on an inherited WM_QUIT: handle=0x%X", hwnd)
	}
}
