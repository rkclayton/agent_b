package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"harness/internal/quietproc"
)

// A copy of the test binary provides the same event, without a visible window.
func TestUpdateProcessFixture(t *testing.T) {
	ready := os.Getenv("AGENTB_DISCOVERY_READY")
	if ready == "" {
		return
	}
	life := newLifetime(os.Getenv("AGENTB_DISCOVERY_DATA"), time.Now)
	life.applicationRoot = filepath.Dir(os.Args[0])
	if os.Getenv("AGENTB_NO_EVENT") == "" {
		watchStopEvent(life.applicationRoot, func() { os.Exit(0) })
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	life.listen = listener.Addr().String()
	go http.Serve(listener, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) }))
	life.begin()
	if err := os.WriteFile(ready, []byte(life.listen), 0600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Minute)
}

func updateProcess(t *testing.T, path, data string, noEvent bool) int {
	t.Helper()
	if _, err := os.Stat(path); os.IsNotExist(err) {
		self, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		if err = copyNativeFile(self, path); err != nil {
			t.Fatal(err)
		}
	}
	ready := filepath.Join(t.TempDir(), "ready")
	cmd := quietproc.Quiet(exec.CommandContext(t.Context(), path, "-test.run=^TestUpdateProcessFixture$"))
	cmd.Env = append(os.Environ(), "AGENTB_DISCOVERY_READY="+ready, "AGENTB_DISCOVERY_DATA="+data)
	if noEvent {
		cmd.Env = append(cmd.Env, "AGENTB_NO_EVENT=1")
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); {
		if addr, err := os.ReadFile(ready); err == nil && len(addr) > 0 {
			if !launchedInstanceReady(filepath.Dir(path), runMarker{PID: cmd.Process.Pid, Created: processCreated(cmd.Process.Pid), Listen: string(addr)}) {
				t.Fatal("started copy did not answer on its verified port")
			}
			return cmd.Process.Pid
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("missing helper")
	return 0
}

func TestSecondCopyPreservesLiveMarker(t *testing.T) {
	data := t.TempDir()
	owner := newLifetime(data, time.Now)
	owner.applicationRoot = t.TempDir()
	owner.begin()
	original, err := readMarker(owner.markerPath)
	if err != nil {
		t.Fatal(err)
	}
	updateProcess(t, filepath.Join(t.TempDir(), "Agent_b.exe"), data, false)
	current, err := readMarker(owner.markerPath)
	if err != nil || !bytes.Equal(original, current) {
		t.Fatal("second copy replaced live marker")
	}
	log, err := os.ReadFile(owner.logPath)
	if err != nil || !strings.Contains(string(log), "marker") {
		t.Fatal("second copy did not log marker ownership")
	}
}

func TestInstallerFindsRunningImage(t *testing.T) {
	for _, mode := range []string{"foreign-marker", "replacing", "no-event", "two"} {
		t.Run(mode, func(t *testing.T) {
			app, data := t.TempDir(), t.TempDir()
			exe := filepath.Join(app, "Agent_b.exe")
			pid := updateProcess(t, exe, data, mode == "no-event")
			if mode == "replacing" {
				if err := os.Rename(exe, exe+".replacing"); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(exe, []byte("incomplete"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			second := 0
			if mode == "two" {
				second = updateProcess(t, exe, data, false)
			}
			otherApp := t.TempDir()
			other := updateProcess(t, filepath.Join(otherApp, "Agent_b.exe"), t.TempDir(), false)
			raw, _ := json.Marshal(runMarker{PID: other, Created: processCreated(other), Application: otherApp})
			if err := os.WriteFile(filepath.Join(data, "agent_b-run.json"), raw, 0600); err != nil {
				t.Fatal(err)
			}
			log := openInstallLog(data, true)
			defer log.close()
			left := filepath.Join(app, "WebView2Loader.dll.installing")
			if err := os.WriteFile(left, []byte("stale"), 0600); err != nil {
				t.Fatal(err)
			}
			before, _ := fileSHA256(exe)
			stopped, err := stopNativeInstalledProcess(app, data, log)
			if !processRunning(other, processCreated(other)) {
				t.Fatal("closed other copy")
			}
			if mode == "no-event" {
				var busy *runningInstallError
				if !errors.As(err, &busy) {
					t.Fatal("missing PID error", err)
				}
				log.busyPID = busy.pid
				sentence, action := log.failureMessage(err.Error())
				if sentence+" "+action != fmt.Sprintf("agent_b is still running (PID %d). Close it and run the update again.", pid) {
					t.Fatal(sentence, action)
				}
				if _, e := os.Stat(left); e != nil {
					t.Fatal("cleanup before stop", e)
				}
				after, _ := fileSHA256(exe)
				if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("agent_b is still running (PID %d). Close it and run the update again.", pid)) || stopped || before != after || !processRunning(pid, 0) {
					t.Fatal("wrong refusal or changed install", err)
				}
				return
			}
			if !stopped || err != nil || processRunning(pid, 0) || second != 0 && processRunning(second, 0) {
				t.Fatalf("old image not stopped: %v %v", stopped, err)
			}
			if err = clearInstallRemainders(app); err != nil {
				t.Fatal(err)
			}
			for _, path := range []string{left, exe + ".replacing"} {
				if _, err = os.Stat(path); !os.IsNotExist(err) {
					t.Fatal("stale", err)
				}
			}
			self, _ := os.Executable()
			if err := copyNativeFile(self, exe); err != nil {
				t.Fatal(err)
			}
			fresh := updateProcess(t, exe, data, false)
			if current, e := readMarker(filepath.Join(data, "agent_b-run.json")); e != nil || !bytes.Equal(raw, current) {
				t.Fatal("foreign marker changed")
			}
			if fresh == pid || !processRunning(fresh, 0) {
				t.Fatal("updated copy did not start")
			}
		})
	}
}
