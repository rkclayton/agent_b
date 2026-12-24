package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"harness/internal/updater"
)

// Item 3cx: each start-up step writes its name as it begins, over the one before.
// A clean exit removes the file, so what the next launch finds is where the last
// one stopped. It is said once, to the diagnostics and in the log.

type stoppedStep struct {
	PID     int    `json:"pid"`
	Created int64  `json:"created"`
	Step    string `json:"step"`
	Failure string `json:"failure,omitempty"`
	At      string `json:"at"`
}

type stoppedReport struct{ phase, step, failure, at string }

// startupSteps is this process's own record; path is empty until the data root is
// known, and stays empty when another live process owns the file.
var startupSteps struct {
	sync.Mutex
	path    string
	current stoppedStep
}

// stoppedReports waits for the telemetry sender, which starts later than the read.
var stoppedReports []stoppedReport

func startupStepPath(dataRoot string) string { return filepath.Join(dataRoot, "startup-step.json") }

// beginStartupSteps reads what the last launch left, then takes the file over.
func beginStartupSteps(dataRoot string) (stoppedReport, bool) {
	path := startupStepPath(dataRoot)
	var last stoppedStep
	if raw, err := os.ReadFile(path); err == nil && json.Unmarshal(raw, &last) == nil && last.PID > 0 && processRunning(last.PID, last.Created) {
		return stoppedReport{}, false
	}
	startupSteps.Lock()
	startupSteps.path = path
	startupSteps.current = stoppedStep{PID: os.Getpid(), Created: processCreated(os.Getpid())}
	startupSteps.Unlock()
	if last.Step == "" {
		return stoppedReport{}, false
	}
	failure := last.Failure
	if failure == "" {
		failure = "process_exit"
		if len(pendingCrashReports(dataRoot)) > 0 {
			failure = "crash"
		}
	}
	return stoppedReport{"startup", last.Step, failure, last.At}, true
}

func startupStep(step string) { writeStartupStep(step, "") }

// startupStopped names why the step in hand failed; the step stays as it was.
func startupStopped(reason string) { writeStartupStep("", reason) }

func writeStartupStep(step, reason string) {
	startupSteps.Lock()
	defer startupSteps.Unlock()
	if startupSteps.path == "" {
		return
	}
	if step != "" {
		startupSteps.current.Step, startupSteps.current.Failure = step, ""
	}
	if reason != "" {
		startupSteps.current.Failure = startupFailureClass(startupSteps.current.Step, reason)
	}
	startupSteps.current.At = time.Now().UTC().Format(time.RFC3339Nano)
	raw, _ := json.Marshal(startupSteps.current)
	_ = os.MkdirAll(filepath.Dir(startupSteps.path), 0o700)
	_ = os.WriteFile(startupSteps.path, raw, 0o600)
}

func endStartupSteps() {
	startupSteps.Lock()
	defer startupSteps.Unlock()
	if startupSteps.path != "" {
		_ = os.Remove(startupSteps.path)
		startupSteps.path = ""
	}
}

func currentStartupStep() string {
	startupSteps.Lock()
	defer startupSteps.Unlock()
	return startupSteps.current.Step
}

func startupFailureClass(step, reason string) string {
	if class := updater.FailureClass(reason); class != "other" || step != "config" {
		return class
	}
	return "settings"
}

// installStep is the receiver's word for one of the installer's phase names.
func installStep(phase string) string {
	switch phase {
	case "preflight", "checking the candidate":
		return "verify"
	case "stopping the running application":
		return "stop_old"
	case "copying the application", "seeding the configuration":
		return "copy"
	case "registering the application":
		return "register"
	case "restarting", "finished", "finishing":
		return "start"
	}
	return "other"
}

// plainFailure is the sentence and the one action a person reads. The step and
// the technical reason belong under Details.
func plainFailure(install bool, class string) (string, string) {
	what, again := "agent_b could not start", "try again"
	if install {
		what, again = "agent_b was not installed", "run the installer again"
	}
	then := func(cause, action string) (string, string) {
		return what + ": " + cause, action + ", then " + again + "."
	}
	switch class {
	case "access":
		return then("Windows did not allow a file to be changed.", "Check that you may write to its folder")
	case "locked":
		return then("another program is using one of its files.", "Close other agent_b windows")
	case "disk_full":
		return then("the disk is full.", "Free some space")
	case "network":
		return then("the network did not answer.", "Check your connection")
	case "signature":
		return then("the file is damaged or not ours.", "Download it from agentb.app")
	case "port_busy":
		return then("another program is using its network port.", "Close that program or restart Windows")
	case "settings":
		return then("its settings file cannot be read.", "Correct the line named under Details")
	case "timeout":
		return then("it took too long.", "Restart Windows")
	}
	return what + ".", strings.ToUpper(again[:1]) + again[1:] + "."
}
