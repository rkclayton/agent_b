package main

import (
	"archive/zip"
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"harness/internal/buildinfo"
	"harness/internal/quietproc"
	"harness/internal/updater"
	"harness/internal/web"
)

type installOptions struct {
	modelURL, modelKey string
	quiet              bool
	sourceDir          string
	dataRoot           string
	noStart            bool
	allUsers           bool
	reopenSession      string
	reopenWindow       bool
}

func installOperatorSID(tokenUser func() (string, error), _ func() (string, error)) (string, error) {
	return tokenUser()
}

type installProgress struct {
	Retained bool   `json:"retained,omitempty"`
	From     string `json:"from,omitempty"`
	At       string `json:"at"`
	Phase    string `json:"phase"`
	Text     string `json:"text"`
	Done     bool   `json:"done,omitempty"`
	OK       bool   `json:"ok,omitempty"`
}

const installProgressName = "install-progress.jsonl"

var installBundleMagic = []byte("AGENTBUNDLE0001!")

const installBundleFooterSize = 16 + 8 + sha256.Size

func installProgressPath(dataRoot string) string {
	return filepath.Join(dataRoot, installProgressName)
}

func appendProgress(dataRoot string, entry installProgress) {
	entry.Retained = entry.Done
	entry.At = time.Now().UTC().Format(time.RFC3339Nano)
	encoded, err := json.Marshal(entry)
	if err != nil {
		return
	}
	file, err := os.OpenFile(installProgressPath(dataRoot), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer file.Close()
	_, _ = file.Write(append(encoded, '\n'))
}

func phaseFor(line string) string {
	switch {
	case strings.HasPrefix(line, "PREFLIGHT"):
		return "preflight"
	case strings.HasPrefix(line, "CANDIDATE:"):
		return "checking the candidate"
	case strings.HasPrefix(line, "STOPPING") || strings.HasPrefix(line, "STOPPED"):
		return "stopping the running application"
	case strings.HasPrefix(line, "CREATED") || strings.HasPrefix(line, "Application:"):
		return "copying the application"
	case strings.HasPrefix(line, "INSTALLATION COMPLETE"):
		return "finishing"
	case strings.HasPrefix(line, "INSTALLATION FAILED"):
		return "failed"
	}
	return ""
}

func installStepText(phase string) string {
	switch phase {
	case "checking the candidate", "preflight":
		return "Verifying the update"
	case "stopping the running application":
		return "Closing the previous version"
	case "copying the application", "starting":
		return "Installing the update"
	case "finishing":
		return "Finishing the update"
	case "restarting":
		return "Opening agent_b"
	default:
		return "Preparing the update"
	}
}

func windowsPowerShell() string {
	return filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
}

// Set at release build time from the public profile's durable EKU.
var agentBReleaseProfile string

func installSignatureSubjects(outer, payload string, testMode bool) (string, string, error) {
	outerSignature, err := updater.InspectSignature(outer)
	if err != nil {
		return "", "", fmt.Errorf("outer signature inspection failed: %w", err)
	}
	outerLine, err := outerSignatureDecision(outerSignature.Status, outerSignature.Subject)
	if err != nil {
		return "", "", err
	}
	if testMode {
		sig, err := updater.InspectSignature(payload)
		if err == nil && sig.Status == "Valid" && sig.Subject == "CN=Agent_b Disposable Test Signing" {
			return outerLine, sig.Subject, nil
		}
	}
	subject, err := updater.ReleaseSigner(payload, agentBReleaseProfile)
	if err != nil {
		return "", "", err
	}
	return outerLine, subject, nil
}

func installerSignatureAnswerWith(outer, payload string, inspect func(string, string, bool) (string, string, error)) (string, error) {
	outerLine, payloadSigner, err := inspect(outer, payload, false)
	if err != nil {
		return "installer signature verification failed: " + err.Error(), err
	}
	return fmt.Sprintf("%s, payload signature: AgentB release key (%s) — verified", outerLine, payloadSigner), nil
}

// inspectInstaller answers the same signature question as a real install, but
// only extracts the bounded embedded bundle to a temporary directory. It opens
// no install log, resolves no install roots, stops and starts no process, and
// never enables the disposable-test signer exception.
func inspectInstaller(executable string) (string, error) {
	source, cleanup, found, err := extractInstallBundle(executable)
	if err != nil {
		return "installer signature verification failed: embedded installer payload is invalid: " + err.Error(), err
	}
	if !found {
		err = errors.New("embedded installer payload is missing")
		return "installer signature verification failed: " + err.Error(), err
	}
	defer cleanup()
	return installerSignatureAnswerWith(executable, filepath.Join(source, "agentb.exe"), installSignatureSubjects)
}

func outerSignatureDecision(status, subject string) (string, error) {
	if strings.TrimSpace(subject) == "" {
		subject = "none"
	}
	line := fmt.Sprintf("outer: %s %s", status, subject)
	if status == "HashMismatch" {
		return line, errors.New(line)
	}
	return line, nil
}

func runInstall(options installOptions, args []string) (result int) {
	if (options.modelKey != "" && strings.TrimSpace(options.modelURL) == "") || len(options.modelURL) > 2048 || len(options.modelKey) > 8192 {
		fmt.Fprintln(os.Stderr, "Setup requires --model with --key, and the model address or key must fit the setup fields.")
		return 2
	}
	started := time.Now()
	dataRoot := installDataRoot(options.dataRoot, args)
	application := installerArgument(args, "ApplicationDirectory", defaultInstallRoot(options.allUsers))
	whatIf := installerFlagPresent(args, "WhatIf")
	testNoWindow := false
	if !options.noStart && !whatIf {
		var err error
		testNoWindow, err = installWindowlessTest(args, application, dataRoot)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	unlock, err := lockSetup(application)
	if err != nil {
		log := openInstallLog(dataRoot, options.quiet)
		defer log.close()
		return log.fail("cannot coordinate setup: %v", err)
	}
	if unlock == nil {
		return 0
	}
	defer unlock()
	// 30k: an update he started from the app has closed its window by now; if it fails,
	// the box is the only place he can see why. A test never gets one: its roots are not
	// the canonical ones, or it turned the window off.
	appStarted := options.reopenWindow && !installerFlagPresent(args, "TestMode") && !installerFlagPresent(args, "NativeTestMode") && !installerFlagPresent(args, "WhatIf") && canonicalInstallRoot(application)
	log := openInstallLog(dataRoot, options.quiet && !appStarted)
	defer log.close()
	setStatus, stopStatus := func(string) {}, func() {}
	if appStarted {
		setStatus, stopStatus = showInstallStatus("Verifying the update")
		log.beforeFailure = stopStatus
		defer stopStatus()
	}
	_ = os.Remove(installProgressPath(dataRoot))
	from := currentDisplayVersion(application)
	appendProgress(dataRoot, installProgress{Phase: "preflight", Text: "Installing agent_b " + buildinfo.Current().Tag, From: from})
	if !whatIf {
		defer func() {
			action, phase, outcome := "install", "verify", "ok"
			if options.reopenWindow {
				action = "update"
			}
			if result != 0 {
				outcome = "failed"
			}
			if entries, _ := readInstallProgress(dataRoot); len(entries) > 0 {
				for _, p := range entries {
					if p.Phase != "warning" && p.Phase != "telemetry" && p.Phase != "finished" {
						phase = p.Phase
					}
				}
			}
			if result != 0 {
				kept, _, _ := readInstallMarker(dataRoot)
				kept.Phase, kept.Failure, kept.Reported, kept.Version = phase, updater.FailureClass(log.failure), false, buildinfo.Current().Tag
				_ = writeInstallMarker(dataRoot, kept)
			}
			updater.RecordAttempt(dataRoot, action, phase, from, buildinfo.Current().Tag, outcome, log.failure, started)
		}()
	}
	defer func() {
		if result != 0 {
			entries, _ := readInstallProgress(dataRoot)
			finished := false
			for _, entry := range entries {
				finished = finished || entry.Done
			}
			if len(entries) > 0 && !finished {
				appendProgress(dataRoot, installProgress{Phase: entries[len(entries)-1].Phase, Text: "Installer failed. Transcript: " + log.location(), Done: true})
			}
		}
	}()
	installDone := make(chan struct{})
	log.printf("install: starting; data root %s", dataRoot)
	log.printf("install: application root %s", installerArgument(args, "ApplicationDirectory", defaultInstallRoot(options.allUsers)))

	appendProgress(dataRoot, installProgress{Phase: "checking the candidate", Text: "Checking the candidate"})
	if !whatIf {
		_ = writeInstallMarker(dataRoot, InstallMarker{Phase: "checking the candidate", Version: buildinfo.Current().Tag, Quiet: options.quiet})
	}
	source := options.sourceDir
	var removeSource func()
	embeddedBundle := false
	if source == "" {
		executable, err := os.Executable()
		if err != nil {
			return log.fail("cannot locate this executable: %v", err)
		}
		source = filepath.Dir(executable)
		if embedded, cleanup, found, extractErr := extractInstallBundle(executable); extractErr != nil {
			return log.fail("embedded installer payload is invalid: %v", extractErr)
		} else if found {
			source, removeSource = embedded, cleanup
			embeddedBundle = true
			defer removeSource()
			log.printf("install: verified and extracted the embedded application payload")
			acceptDisposable := installerFlagPresent(args, "TestMode") || installerFlagPresent(args, "NativeTestMode") || installerFlagPresent(args, "WhatIf")
			outerLine, payloadSigner, signatureErr := installSignatureSubjects(executable, filepath.Join(source, "agentb.exe"), acceptDisposable)
			if signatureErr != nil {
				return log.fail("installer signature verification failed: %v", signatureErr)
			}
			log.printf("%s, payload signature: AgentB release key (%s) — verified", outerLine, payloadSigner)
		}
	}
	log.printf("install: source %s", source)
	script := filepath.Join(source, "scripts", "install-Agent_b.ps1")
	if _, err := os.Stat(script); err != nil {
		return log.fail("%s is missing; run this from the candidate folder", script)
	}

	marker := InstallMarker{Phase: "starting", Version: currentDisplayVersion(source), Source: source, Quiet: options.quiet}
	if err := writeInstallMarker(dataRoot, marker); err != nil {
		return log.fail("could not record that the install began: %v", err)
	}
	appendProgress(dataRoot, installProgress{Phase: "starting", Text: "Installing agent_b " + marker.Version})

	var waitInstaller func() error
	nativeInstall := !options.allUsers && !installerFlagPresent(args, "WhatIf") && (!installerFlagPresent(args, "TestMode") || installerFlagPresent(args, "NativeTestMode"))
	if nativeInstall {
		waitInstaller = func() error {
			_, err := runNativePerUserInstall(source, args, dataRoot, log)
			if err != nil {
				log.printf("INSTALLATION FAILED: %v", err)
			}
			return err
		}
		log.printf("install: native per-user installer selected")
	} else {
		powershell := windowsPowerShell()
		scriptArgs := []string{"-NoLogo", "-NoProfile", "-File", script, "-ProgressFile", installProgressPath(dataRoot)}
		if options.allUsers {
			scriptArgs = append(scriptArgs, "-AllUsers")
		}
		if embeddedBundle {
			scriptArgs = append(scriptArgs, "-EmbeddedBundle")
		}
		scriptArgs = append(scriptArgs, args...)
		command := exec.Command(powershell, scriptArgs...)
		quietproc.Quiet(command)
		command.Dir = source
		for _, variable := range os.Environ() {
			if strings.EqualFold(strings.SplitN(variable, "=", 2)[0], "PSModulePath") {
				continue
			}
			command.Env = append(command.Env, variable)
		}
		command.Stdout, command.Stderr = log.writer(), log.writer()
		detachChild(command)
		if err := command.Start(); err != nil {
			return log.fail("could not start the installer: %v", err)
		}
		log.printf("install: the elevated installer is running as PID %d; it does not depend on this window", command.Process.Pid)
		waitInstaller = command.Wait
	}

	lastPhase := "starting"
	followed := make(chan struct{})
	go func() {
		defer close(followed)
		for {
			entries, err := readInstallProgress(dataRoot)
			if err == nil && len(entries) > 0 {
				if phase := entries[len(entries)-1].Phase; phase != "" && phase != lastPhase {
					lastPhase = phase
					setStatus(installStepText(phase))
					marker.Phase = phase
					_ = writeInstallMarker(dataRoot, marker)
				}
			}
			select {
			case <-time.After(250 * time.Millisecond):
			case <-installDone:
				return
			}
		}
	}()
	waitErr := waitInstaller()
	close(installDone)
	<-followed
	if entries, err := readInstallProgress(dataRoot); err == nil && len(entries) > 0 {
		lastPhase = entries[len(entries)-1].Phase
	}
	code := 0
	if waitErr != nil {
		code = 1
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			code = exitErr.ExitCode()
		}
	}

	finish := installProgress{Phase: "finished", Text: "Agent_b " + marker.Version + " is installed.", Done: true, OK: true}
	if code == 0 {
		if err := clearInstallMarker(dataRoot); err != nil {
			log.printf("install: the install finished but its marker could not be cleared: %v", err)
		}
		applicationRoot := installerArgument(args, "ApplicationDirectory", defaultInstallRoot(options.allUsers))
		operatorDataRoot := installerArgument(args, "DataDirectory", filepath.Join(os.Getenv("LOCALAPPDATA"), "Agent_b"))
		if !whatIf && strings.TrimSpace(options.modelURL) != "" {
			if err := web.StageInstallModel(operatorDataRoot, strings.TrimSpace(options.modelURL), options.modelKey); err != nil {
				log.printf("install: could not prepare model setup in the Windows credential store")
			}
		}
		if options.noStart || whatIf {
			appendProgress(dataRoot, finish)
			if whatIf {
				log.printf("AUTOSTART SKIPPED: -WhatIf was requested. Log: %s", log.location())
			} else {
				log.printf("AUTOSTART SKIPPED: -NoStart was requested. Log: %s", log.location())
			}
			return 0
		}
		setStatus(installStepText("restarting"))
		appendProgress(dataRoot, installProgress{Phase: "restarting", Text: "Starting agent_b " + marker.Version})
		if err := launchInstalledAgent(applicationRoot, operatorDataRoot, options.reopenSession, !testNoWindow, log); err != nil {
			appendProgress(dataRoot, installProgress{Phase: "restarting", Text: fmt.Sprintf("agent_b %s was installed but failed to start: %v. Transcript: %s", marker.Version, err, log.location()), Done: true})
			return log.fail("agent_b was installed but failed to start: %v", err)
		}
		stopStatus()
		leftInPlace, err := completeInstallMigration(applicationRoot, operatorDataRoot, installerFlagPresent(args, "TestMode"), log)
		if err != nil {
			appendProgress(dataRoot, installProgress{Phase: "finished", Text: fmt.Sprintf("agent_b %s started, but legacy migration cleanup failed: %v. Transcript: %s", marker.Version, err, log.location()), Done: true})
			return log.fail("agent_b started, but legacy migration cleanup failed: %v", err)
		}
		if leftInPlace != "" {
			log.printf("%s", leftInPlace)
			appendProgress(dataRoot, installProgress{Phase: "warning", Text: leftInPlace, OK: true})
		}
		appendProgress(dataRoot, finish)
		log.printf("AUTOSTART COMPLETE: Agent_b started natively from %s. Log: %s", filepath.Join(applicationRoot, "Agent_b.exe"), log.location())
		return 0
	}
	if version, reason, restart := installRestartDetails(log.location()); restart && !options.noStart {
		applicationRoot := installerArgument(args, "ApplicationDirectory", defaultInstallRoot(options.allUsers))
		operatorDataRoot := installerArgument(args, "DataDirectory", filepath.Join(os.Getenv("LOCALAPPDATA"), "Agent_b"))
		if err := launchInstalledAgent(applicationRoot, operatorDataRoot, options.reopenSession, !testNoWindow, log); err != nil {
			log.printf("RESTART FAILED: %s after %s: %v", version, reason, err)
		} else {
			log.printf("RESTARTED: %s after %s.", version, reason)
		}
	}
	failureText := fmt.Sprintf("The install stopped during %s (exit %d). It is safe to run again.", lastPhase, code)
	if reason := installerFailureReason(log.location()); reason != "" {
		failureText = reason + " It is safe to run again."
	}
	log.failure = failureText
	if waitErr != nil {
		log.failure += " " + waitErr.Error()
	}
	var busy *runningInstallError
	if errors.As(waitErr, &busy) {
		log.busyPID = busy.pid
	}
	sentence, action := log.failureMessage(log.failure)
	failureText = sentence + " " + action + " " + failureText + " Transcript: " + log.location()
	appendProgress(dataRoot, installProgress{Phase: lastPhase, Text: failureText, Done: true})
	marker.Phase, marker.Failure = lastPhase, updater.FailureClass(log.failure)
	_ = writeInstallMarker(dataRoot, marker)
	log.printf("install: the installer exited %d during %s", code, lastPhase)
	if nativeInstall && waitErr != nil {
		log.printf("INSTALLATION FAILED: %v", waitErr)
	}
	if !options.quiet || appStarted {
		stopStatus()
		log.showFailure(log.failure)
	}
	return code
}

func installerFailureReason(transcript string) string {
	if strings.TrimSpace(transcript) == "" {
		return ""
	}
	data, err := os.ReadFile(transcript)
	if err != nil {
		return ""
	}
	const marker = "INSTALLATION FAILED:"
	reason := ""
	for _, line := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		at := strings.Index(line, marker)
		if at < 0 {
			continue
		}
		if text := strings.TrimSpace(line[at:]); text != marker {
			reason = text
		}
	}
	return reason
}

func installDataRoot(explicit string, args []string) string {
	if strings.TrimSpace(explicit) != "" {
		return explicit
	}
	return installerArgument(args, "DataDirectory", filepath.Join(os.Getenv("LOCALAPPDATA"), "Agent_b"))
}

func defaultInstallRoot(allUsers bool) string {
	if allUsers {
		return filepath.Join(os.Getenv("ProgramFiles"), "Agent_b")
	}
	return filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", "Agent_b")
}

func installerFlagPresent(arguments []string, wanted string) bool {
	for _, argument := range arguments {
		if strings.EqualFold(flagName(argument), wanted) {
			return true
		}
	}
	return false
}

func completeInstallMigration(applicationRoot, dataRoot string, testMode bool, log *installLog) (string, error) {
	marker := filepath.Join(dataRoot, "migration-pending.json")
	if _, err := os.Stat(marker); errors.Is(err, os.ErrNotExist) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	markerBytes, err := os.ReadFile(marker)
	if err != nil {
		return "", err
	}
	var migration struct {
		LegacyRoot string `json:"legacy_application_directory"`
	}
	if err := json.Unmarshal(markerBytes, &migration); err != nil {
		return "", err
	}
	arguments := []string{"-NoLogo", "-NoProfile", "-File", filepath.Join(applicationRoot, "scripts", "complete-install-migration.ps1"), "-DataDirectory", dataRoot}
	if testMode {
		arguments = append(arguments, "-TestMode")
	}
	command := exec.Command(windowsPowerShell(), arguments...)
	quietproc.Quiet(command)
	var output bytes.Buffer
	command.Stdout = &output
	command.Stderr = &output
	if err := command.Run(); err != nil {
		text := output.String()
		lower := strings.ToLower(strings.ReplaceAll(text, "\x00", ""))
		if strings.Contains(text, "UnauthorizedAccessException") ||
			strings.Contains(lower, "access to the path") && strings.Contains(lower, "denied") ||
			strings.Contains(lower, "being used by another process") {
			return fmt.Sprintf("MIGRATION LEFT IN PLACE: access denied — remove it from an elevated shell: %s; registered shortcuts and Installed apps point to the per-user copy, so no launcher under this legacy tree is used.", migration.LegacyRoot), nil
		}
		_, _ = io.WriteString(log.writer(), text)
		return "", err
	}
	text := output.String()
	_, _ = io.WriteString(log.writer(), text)
	clean := strings.TrimSpace(strings.ReplaceAll(text, "\x00", ""))
	if strings.Contains(clean, "MIGRATION LEFT IN PLACE:") {
		return clean, nil
	}
	return "", nil
}

func installRestartDetails(path string) (string, string, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", "", false
	}
	version, reason := "", ""
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if index := strings.Index(line, "RESTART VERSION: "); index >= 0 {
			version = strings.TrimSpace(line[index+len("RESTART VERSION: "):])
		}
		if index := strings.Index(line, "RESTART REASON: "); index >= 0 {
			reason = strings.TrimSpace(line[index+len("RESTART REASON: "):])
		}
	}
	return version, reason, version != "" && reason != ""
}

func installerArgument(arguments []string, name, fallback string) string {
	for index, argument := range arguments {
		trimmed := strings.TrimLeft(argument, "-")
		key, value, hasValue := strings.Cut(trimmed, "=")
		if !strings.EqualFold(key, name) {
			continue
		}
		if hasValue && strings.TrimSpace(value) != "" {
			return value
		}
		if index+1 < len(arguments) && strings.TrimSpace(arguments[index+1]) != "" {
			return arguments[index+1]
		}
	}
	return fallback
}

func launchInstalledAgent(applicationRoot, dataRoot, sessionID string, reopenWindow bool, log *installLog) error {
	configuration := filepath.Join(dataRoot, "harness.json")
	if err := launchNativeInstalled(applicationRoot, dataRoot, configuration, sessionID, reopenWindow, false); err != nil {
		return err
	}
	log.printf("agent_b is ready at http://127.0.0.1:%s/chat", installedPort(configuration))
	return nil
}

func installedLaunchArguments(applicationRoot, dataRoot, sessionID string, reopenWindow bool) []string {
	args := []string{"-config", filepath.Join(dataRoot, "harness.json"), "-app-root", applicationRoot, "-data-root", dataRoot}
	if reopenWindow {
		args = append(args, "-window")
	}
	if sessionID != "" {
		args = append(args, "-reopen-session", sessionID)
	}
	return args
}

// launchNativeInstalled is the installed entry point: no shell, detached lifetime,
// serialized starts, and readiness checked against the exact process incarnation.
const installedStartupTimeout = 300 * time.Second

func launchNativeInstalled(application, data, configuration, sessionID string, window, atLogon bool) (result error) {
	defer func() {
		if result != nil {
			appendLauncherMessage(data, result.Error())
		}
	}()
	unlock, err := lockInstalledLaunch()
	if err != nil {
		return err
	}
	defer unlock()
	quit := filepath.Join(data, "autostart-disabled")
	if _, err := os.Stat(quit); err == nil {
		if atLogon {
			return nil
		}
		if err := os.Remove(quit); err != nil {
			return err
		}
	}
	window = window && !atLogon
	if pid, ready := verifiedExistingInstance(data, application, false); ready {
		if window {
			if _, activated := activateExistingInstance(data, application); !activated {
				return fmt.Errorf("agent_b is running as PID %d, but its host window could not be activated", pid)
			}
		}
		appendInstalledDecision(data, fmt.Sprintf("Agent_b is already running (PID %d answering on port %s); no new server was started.", pid, installedPort(configuration)))
		return nil
	}
	encoded, err := os.ReadFile(configuration)
	if err != nil {
		return fmt.Errorf("Configuration error: %w", err)
	}
	var cfg struct {
		Listen string `json:"listen"`
	}
	if err := json.Unmarshal(encoded, &cfg); err != nil {
		var syntax *json.SyntaxError
		if errors.As(err, &syntax) {
			return fmt.Errorf("settings file is not valid JSON at line %d", 1+bytes.Count(encoded[:min(int64(len(encoded)), syntax.Offset)], []byte("\n")))
		}
		return fmt.Errorf("Configuration error: %w", err)
	}
	if _, _, err := net.SplitHostPort(cfg.Listen); err != nil {
		return fmt.Errorf("Configuration error: %w", err)
	}
	// An occupied port is never treated as this application's readiness.
	probe, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return fmt.Errorf("listen port is already in use or unavailable (port %s): %w", installedPort(configuration), err)
	}
	_ = probe.Close()
	var marker runMarker
	if raw, err := readMarker(filepath.Join(data, "agent_b-run.json")); err == nil && json.Unmarshal(raw, &marker) == nil && strings.EqualFold(filepath.Clean(marker.Application), filepath.Clean(application)) && processRunning(marker.PID, marker.Created) {
		return fmt.Errorf("agent_b process %d is still running but not responding; it was not closed", marker.PID)
	}
	if err := os.MkdirAll(filepath.Join(data, "logs"), 0o700); err != nil {
		return err
	}
	args := installedLaunchArguments(application, data, sessionID, window)
	args[1] = configuration
	if (window || atLogon) && canonicalInstallRoot(application) {
		args = append(args, "-desktop-tray")
	}
	startupPath := filepath.Join(data, "logs", launcherLogName)
	_, previousSize := lastNonemptyLine(startupPath, 1)
	args = append(args, "-startup-log", startupPath)
	pid, err := startBrowserDetached(filepath.Join(application, "Agent_b.exe"), args, data)
	if err != nil {
		return fmt.Errorf("startup process error: %w", err)
	}
	created := processCreated(pid)
	deadline := time.Now().Add(installedStartupTimeout)
	for time.Now().Before(deadline) {
		if serving, ready := verifiedExistingInstance(data, application, false); ready && serving == pid || serving != pid && launchedInstanceReady(application, runMarker{PID: pid, Created: created, Listen: cfg.Listen}) {
			appendInstalledDecision(data, fmt.Sprintf("Agent_b is ready (PID %d answering on port %s); started as process %d.", pid, installedPort(configuration), pid))
			// 30k: when the window was asked for, answering is not done; the window is.
			if window && !waitForVisibleWindow(pid, created, installedWindowTimeout) {
				return fmt.Errorf("agent_b started as process %d but its window did not open within %d seconds", pid, int(installedWindowTimeout/time.Second))
			}
			return nil
		}
		if !processRunning(pid, created) {
			line, size := lastNonemptyLine(startupPath, 16<<10)
			if size <= previousSize || line == "" {
				line = "the app closed before reporting a reason"
			}
			return fmt.Errorf("%s\nStartup process %d exited. Log: %s", line, pid, startupPath)
		}
		time.Sleep(100 * time.Millisecond)
	}
	return fmt.Errorf("agent_b process %d did not answer within 300 seconds; left running for diagnosis", pid)
}

func installedPort(configuration string) string {
	var cfg struct {
		Listen string `json:"listen"`
	}
	data, _ := os.ReadFile(configuration)
	_ = json.Unmarshal(data, &cfg)
	_, port, _ := net.SplitHostPort(cfg.Listen)
	return port
}

func appendInstalledDecision(data, message string) {
	life := newLifetime(data, time.Now)
	life.logPath = filepath.Join(data, "logs", "launcher.log")
	life.append(message)
}

// lastNonemptyLine reads only a bounded tail: launcher-errors.log is append-only
// and may span many starts over the life of an installation.
func lastNonemptyLine(path string, limit int64) (string, int64) {
	file, err := os.Open(path)
	if err != nil {
		return "", -1
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", -1
	}
	start := info.Size() - limit
	if start < 0 {
		start = 0
	}
	tail := make([]byte, info.Size()-start)
	if _, err := file.ReadAt(tail, start); err != nil && err != io.EOF {
		return "", info.Size()
	}
	lines := strings.Split(string(tail), "\n")
	for index := len(lines) - 1; index >= 0; index-- {
		if line := strings.TrimSpace(lines[index]); line != "" {
			return line, info.Size()
		}
	}
	return "", info.Size()
}

func extractInstallBundle(executable string) (string, func(), bool, error) {
	file, err := os.Open(executable)
	if err != nil {
		return "", nil, false, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || info.Size() < installBundleFooterSize {
		return "", nil, false, err
	}
	tailSize := info.Size()
	if tailSize > 4<<20 {
		tailSize = 4 << 20
	}
	tail := make([]byte, tailSize)
	if _, err := file.ReadAt(tail, info.Size()-tailSize); err != nil {
		return "", nil, false, err
	}
	footerIndex := bytes.LastIndex(tail, installBundleMagic)
	if footerIndex < 0 || footerIndex+installBundleFooterSize > len(tail) {
		return "", nil, false, nil
	}
	footer := tail[footerIndex : footerIndex+installBundleFooterSize]
	footerOffset := info.Size() - tailSize + int64(footerIndex)
	length := int64(0)
	for index := 0; index < 8; index++ {
		length |= int64(footer[16+index]) << (8 * index)
	}
	if length <= 0 || length > 256<<20 || length > footerOffset {
		return "", nil, true, errors.New("bundle length is outside the executable")
	}
	offset := footerOffset - length
	section := io.NewSectionReader(file, offset, length)
	hash := sha256.New()
	if _, err := io.Copy(hash, section); err != nil {
		return "", nil, true, err
	}
	if !bytesEqual(hash.Sum(nil), footer[24:]) {
		return "", nil, true, errors.New("bundle SHA-256 does not match its footer")
	}
	archive, err := zip.NewReader(io.NewSectionReader(file, offset, length), length)
	if err != nil {
		return "", nil, true, err
	}
	root, err := os.MkdirTemp("", "Agent_b-setup-")
	if err != nil {
		return "", nil, true, err
	}
	cleanup := func() { _ = os.RemoveAll(root) }
	fail := func(err error) (string, func(), bool, error) { cleanup(); return "", nil, true, err }
	for _, entry := range archive.File {
		clean := filepath.Clean(filepath.FromSlash(entry.Name))
		if clean == "." || filepath.IsAbs(clean) || strings.HasPrefix(clean, ".."+string(os.PathSeparator)) {
			return fail(errors.New("bundle contains an unsafe path"))
		}
		if entry.UncompressedSize64 > 64<<20 {
			return fail(errors.New("bundle entry is too large"))
		}
		target := filepath.Join(root, clean)
		if entry.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o700); err != nil {
				return fail(err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return fail(err)
		}
		input, err := entry.Open()
		if err != nil {
			return fail(err)
		}
		output, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			input.Close()
			return fail(err)
		}
		_, copyErr := io.Copy(output, io.LimitReader(input, 64<<20))
		closeErr, inputErr := output.Close(), input.Close()
		if copyErr != nil {
			return fail(copyErr)
		}
		if closeErr != nil {
			return fail(closeErr)
		}
		if inputErr != nil {
			return fail(inputErr)
		}
	}
	self := filepath.Join(root, "Agent_b.exe")
	if err := copyFile(executable, self); err != nil {
		return fail(err)
	}
	identity := buildinfo.Current()
	selfHash, err := fileSHA256(executable)
	if err != nil {
		return fail(err)
	}
	manifest := map[string]any{"schema": 1, "tag": identity.Tag, "commit": identity.Commit, "dirty": identity.Dirty, "display": identity.Display, "exe_sha256": selfHash, "exe_bytes": info.Size()}
	encoded, _ := json.MarshalIndent(manifest, "", "  ")
	if err := os.WriteFile(filepath.Join(root, "candidate-final.json"), append(encoded, '\n'), 0o600); err != nil {
		return fail(err)
	}
	return root, cleanup, true, nil
}

func fileSHA256(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", hash.Sum(nil)), nil
}

func bytesEqual(left, right []byte) bool {
	if len(left) != len(right) {
		return false
	}
	var different byte
	for index := range left {
		different |= left[index] ^ right[index]
	}
	return different == 0
}

func copyFile(source, destination string) error {
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer input.Close()
	output, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o700)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(output, input)
	closeErr := output.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}

func currentDisplayVersion(source string) string {
	content, err := os.ReadFile(filepath.Join(source, "scripts", "install-Agent_b.ps1"))
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(content), "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "$displayVersion") {
			continue
		}
		if open := strings.Index(trimmed, "'"); open >= 0 {
			if close := strings.Index(trimmed[open+1:], "'"); close >= 0 {
				return "v" + trimmed[open+1:open+1+close]
			}
		}
	}
	return ""
}

func readInstallProgress(dataRoot string) ([]installProgress, error) {
	file, err := os.Open(installProgressPath(dataRoot))
	if err != nil {
		return nil, err
	}
	defer file.Close()
	entries := []installProgress{}
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		var entry installProgress
		if err := json.Unmarshal(scanner.Bytes(), &entry); err != nil {
			continue
		}
		entries = append(entries, entry)
	}
	if err := scanner.Err(); err != nil && err != io.EOF {
		return entries, err
	}
	return entries, nil
}

func canonicalInstallRoot(applicationRoot string) bool {
	resolved, err := filepath.Abs(applicationRoot)
	if err != nil {
		return false
	}
	for _, allUsers := range []bool{false, true} {
		canonical, err := filepath.Abs(defaultInstallRoot(allUsers))
		if err != nil || canonical == "" {
			continue
		}
		if strings.EqualFold(resolved, canonical) {
			return true
		}
	}
	return false
}

func installWindowlessTest(args []string, application, data string) (bool, error) {
	if os.Getenv("AGENT_B_INSTALL_NO_BROWSER") == "" {
		return false, nil
	}
	if !installerFlagPresent(args, "TestMode") && !installerFlagPresent(args, "NativeTestMode") {
		return false, fmt.Errorf("windowless installation requires disposable test mode")
	}
	temp, err := filepath.EvalSymlinks(os.TempDir())
	if err != nil {
		return false, fmt.Errorf("resolve temporary test root: %w", err)
	}
	for _, root := range []string{application, data} {
		relative, err := filepath.Rel(os.TempDir(), root)
		if err != nil || relative == "." || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			return false, fmt.Errorf("windowless installation requires temporary application and data roots")
		}
		for existing := filepath.Clean(root); ; existing = filepath.Dir(existing) {
			resolved, err := filepath.EvalSymlinks(existing)
			if err == nil {
				relative, err := filepath.Rel(temp, resolved)
				if err != nil || (relative == "." && existing == filepath.Clean(root)) || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
					return false, fmt.Errorf("windowless installation test root resolves outside the temporary directory")
				}
				break
			}
			if !errors.Is(err, os.ErrNotExist) || filepath.Dir(existing) == existing {
				return false, fmt.Errorf("resolve windowless installation test root: %w", err)
			}
		}
	}
	return true, nil
}

// installedWindowTimeout bounds how long an update he started waits, after the new
// version answers, to see its window (30k).
const installedWindowTimeout = 15 * time.Second

func waitForVisibleWindow(pid int, created int64, limit time.Duration) bool {
	for deadline := time.Now().Add(limit); time.Now().Before(deadline); time.Sleep(250 * time.Millisecond) {
		if visibleWindowOf(pid) {
			return true
		}
		if !processRunning(pid, created) {
			return false
		}
	}
	return visibleWindowOf(pid)
}
