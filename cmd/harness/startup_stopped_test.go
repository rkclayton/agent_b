package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"harness/internal/telemetry"
	"harness/internal/updater"
)

func freshStartupSteps(t *testing.T) {
	t.Helper()
	reset := func() { startupSteps.path, startupSteps.current = "", stoppedStep{} }
	reset()
	t.Cleanup(reset)
}

func leaveStep(t *testing.T, root, step, failure string, pid int) {
	t.Helper()
	raw, _ := json.Marshal(stoppedStep{PID: pid, Created: processCreated(pid), Step: step, Failure: failure, At: "2026-12-23T00:00:00Z"})
	if err := os.WriteFile(startupStepPath(root), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func endedPID(t *testing.T) int {
	t.Helper()
	command := exec.Command(os.Args[0], "-test.run=^$")
	if err := command.Run(); err != nil {
		t.Fatal(err)
	}
	return command.Process.Pid
}

// A failure forced at each start-up step is what the next launch reports, once.
func TestEveryStartupStepIsReportedOnceByTheNextLaunch3cx(t *testing.T) {
	gone := endedPID(t)
	for _, c := range []struct{ step, reason, want string }{
		{"config", "configuration error: line 14", "settings"},
		{"config", "open harness.json: Access is denied.", "access"},
		{"data", "write journal: no space left on device", "disk_full"},
		{"listen", "listen tcp 127.0.0.1:8790: bind: Only one usage of each socket address is normally permitted.", "port_busy"},
		{"window", "", "process_exit"},
		{"page", "timed out", "timeout"},
		{"ready", "", "process_exit"},
	} {
		freshStartupSteps(t)
		root := t.TempDir()
		if _, found := beginStartupSteps(root); found {
			t.Fatal("a first launch reported a stop")
		}
		startupStep(c.step)
		if c.reason != "" {
			startupStopped(c.reason)
		}
		leaveStep(t, root, startupSteps.current.Step, startupSteps.current.Failure, gone)
		got, found := beginStartupSteps(root)
		if !found || got.step != c.step || got.failure != c.want || got.phase != "startup" {
			t.Fatalf("%s: got %+v found=%v, want %s", c.step, got, found, c.want)
		}
		startupStep("config")
		endStartupSteps()
		if _, found := beginStartupSteps(root); found {
			t.Fatalf("%s: a clean exit was reported", c.step)
		}
		class, known := telemetry.Classify("startup.stopped")
		picked := telemetry.Pick(class, map[string]any{"phase": got.phase, "step": got.step, "failure_class": got.failure, "path": root})
		if !known || !class.Sent || len(picked) != 3 {
			t.Fatalf("telemetry sends %v", picked)
		}
	}
}

func TestASecondLaunchLeavesARunningCopysStepAlone3cx(t *testing.T) {
	freshStartupSteps(t)
	root := t.TempDir()
	leaveStep(t, root, "ready", "", os.Getpid())
	before, _ := os.ReadFile(startupStepPath(root))
	if _, found := beginStartupSteps(root); found {
		t.Fatal("a running copy was reported as stopped")
	}
	startupStep("listen")
	startupStopped("port is already in use")
	endStartupSteps()
	if after, _ := os.ReadFile(startupStepPath(root)); string(after) != string(before) {
		t.Fatalf("the running copy's record changed: %s", after)
	}
}

func TestACrashAndACleanStopAreToldApart3cx(t *testing.T) {
	for cause, kept := range map[string]bool{"user": false, "installer": false, "session_end": false, "crash": true, "killed": true} {
		freshStartupSteps(t)
		root := t.TempDir()
		beginStartupSteps(root)
		startupStep("ready")
		life := newLifetime(root, time.Now)
		life.begin()
		life.stoppedCause(cause, "test")
		if _, err := os.Stat(startupStepPath(root)); (err == nil) != kept {
			t.Fatalf("%s: record kept = %v, want %v", cause, err == nil, kept)
		}
	}
}

func TestInstallerPhasesUseTheReceiversWords3cx(t *testing.T) {
	for phase, want := range map[string]string{"preflight": "verify", "checking the candidate": "verify", "stopping the running application": "stop_old",
		"copying the application": "copy", "registering the application": "register", "restarting": "start", "starting": "other"} {
		if got := installStep(phase); got != want {
			t.Fatalf("%s = %s, want %s", phase, got, want)
		}
	}
}

// Every class has one sentence and one action, and neither names a file or a log.
func TestEveryFailureHasAPlainSentenceAndAnAction3cx(t *testing.T) {
	for _, install := range []bool{true, false} {
		for _, class := range strings.Fields("access locked disk_full network timeout signature port_busy settings process_exit crash other") {
			sentence, action := plainFailure(install, class)
			if !strings.HasSuffix(sentence, ".") || !strings.HasSuffix(action, ".") || strings.ContainsAny(sentence+action, `\\/_`) && !strings.Contains(sentence, "agent_b") || strings.Contains(sentence+action, "log") {
				t.Fatalf("%s: %q %q", class, sentence, action)
			}
		}
	}
}

func TestARefusedInstallLeavesItsStepAndClass3cx(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "empty")
	if err := os.MkdirAll(source, 0o700); err != nil {
		t.Fatal(err)
	}
	data := filepath.Join(root, "data")
	if code := runInstall(installOptions{quiet: true, noStart: true, sourceDir: source, dataRoot: data}, []string{"-ApplicationDirectory", filepath.Join(root, "app")}); code == 0 {
		t.Fatal("an empty source was installed")
	}
	marker, found, err := readInstallMarker(data)
	if err != nil || !found || installStep(marker.Phase) != "verify" || marker.Failure != updater.FailureClass("") || marker.Reported {
		t.Fatalf("marker = %+v found=%v err=%v", marker, found, err)
	}
}
