package main

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"harness/internal/buildinfo"
	"harness/internal/hostplatform"
	"harness/internal/updater"
)

const linuxUpdateHelper = "linux-update-helper"

var linuxRestart struct {
	sync.RWMutex
	request func()
}

func registerPortableRestart(request func()) {
	linuxRestart.Lock()
	linuxRestart.request = request
	linuxRestart.Unlock()
}

type linuxUpdate struct {
	Target, Data, Unit, Version, Commit, From string
	Args                                      []string
	Parent                                    int
	ParentStart                               int64
	Started                                   time.Time
	Desktop                                   bool
}

func (a *harnessApp) configurePortableUpdater(options *updater.Options) bool {
	executable, err := os.Executable()
	if err != nil {
		return false
	}
	key, _ := hex.DecodeString(buildinfo.PortableReleaseKey)
	target := updater.PortableTarget{Platform: "linux", Arch: runtime.GOARCH, Kind: "headless", File: "agentb-linux-" + runtime.GOARCH + ".tar.gz", PublicKey: key}
	if hostplatform.NativeWindow {
		target = linuxDesktopTarget()
	}
	options.Portable = &target
	options.ApplyPortable = func(asset updater.PortableAsset) error {
		update := linuxUpdate{
			Target: executable, Data: options.DataRoot, Version: asset.Version, Commit: asset.Commit,
			From: buildinfo.Current().Tag, Args: os.Args[1:], Parent: os.Getpid(),
			ParentStart: hostplatform.ProcessCreated(os.Getpid()), Started: time.Now(),
		}
		if target.Kind == "desktop" {
			return a.stageLinuxDesktopUpdate(asset, update, linuxPackageFixture(options.LatestURL))
		}
		var err error
		if update.Unit, err = linuxUpdateUnit(); err != nil {
			return err
		}
		return a.stageLinuxUpdate(asset, update)
	}
	a.cleanup(a.web.Close)
	return true
}

// A user service receives its ordinary restart through systemd. A system
// service cannot be changed with this unprivileged helper.
func linuxUpdateUnit() (string, error) {
	if os.Getenv("INVOCATION_ID") == "" {
		return "", nil
	}
	raw, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return "", errors.New("Could not identify the running Linux service.")
	}
	for _, line := range strings.Split(string(raw), "\n") {
		_, path, ok := strings.Cut(line, "::")
		if !ok {
			continue
		}
		unit := filepath.Base(path)
		if !strings.HasSuffix(unit, ".service") || strings.HasPrefix(unit, "-") {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), updater.InstallOutcomeTimeout)
		output, err := exec.CommandContext(ctx, "/usr/bin/systemctl", "--user", "show", "--property=MainPID", "--value", unit).Output()
		cancel()
		if err == nil && strings.TrimSpace(string(output)) == strconv.Itoa(os.Getpid()) {
			return unit, nil
		}
	}
	return "", errors.New("This system service must be updated by its administrator.")
}

func linuxUpdateDir(target string) string {
	return filepath.Join(filepath.Dir(target), "."+filepath.Base(target)+".update")
}

func linuxStagePath(dir string) string  { return filepath.Join(dir, "next") }
func linuxBackupPath(dir string) string { return filepath.Join(dir, "previous") }
func linuxReadyPath(dir string) string  { return filepath.Join(dir, "ready") }

func cleanLinuxUpdate(dir string) {
	for _, path := range []string{linuxStagePath(dir), linuxReadyPath(dir), linuxBackupPath(dir)} {
		_ = os.Remove(path)
	}
	_ = os.Remove(dir)
}

func extractLinuxUpdate(source, staged string) error {
	file, err := os.Open(source)
	if err != nil {
		return err
	}
	defer file.Close()
	compressed, err := gzip.NewReader(file)
	if err != nil {
		return errors.New("The Linux update archive could not be opened.")
	}
	defer compressed.Close()
	archive := tar.NewReader(compressed)
	seenExecutable, seenReadme := false, false
	for {
		header, err := archive.Next()
		if err == io.EOF {
			if !seenExecutable {
				return errors.New("The Linux update archive contains no executable.")
			}
			return nil
		}
		if err != nil || header.Typeflag != tar.TypeReg {
			return errors.New("The Linux update archive has an unexpected entry.")
		}
		switch header.Name {
		case "README.md":
			if seenReadme {
				return errors.New("The Linux update archive has duplicate entries.")
			}
			seenReadme = true
		case "agentb":
			if seenExecutable || header.Size <= 0 {
				return errors.New("The Linux update archive has an invalid executable.")
			}
			seenExecutable = true
			output, err := os.OpenFile(staged, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o700)
			if err != nil {
				return err
			}
			_, copyErr := io.Copy(output, archive)
			if err := errors.Join(copyErr, output.Sync(), output.Close()); err != nil {
				return err
			}
		default:
			return errors.New("The Linux update archive has an unexpected entry.")
		}
	}
}

func inspectLinuxUpdate(path string, update linuxUpdate) error {
	ctx, cancel := context.WithTimeout(context.Background(), updater.InstallOutcomeTimeout)
	defer cancel()
	output, err := exec.CommandContext(ctx, path, "--version").Output()
	var build buildinfo.Info
	if err != nil || json.Unmarshal(output, &build) != nil || build.Tag != update.Version || build.Commit != update.Commit {
		return errors.New("The executable does not match the signed Linux release.")
	}
	return nil
}

func (a *harnessApp) stageLinuxUpdate(asset updater.PortableAsset, update linuxUpdate) error {
	linuxRestart.RLock()
	request := linuxRestart.request
	linuxRestart.RUnlock()
	if request == nil {
		return errors.New("The app is still starting.")
	}
	info, err := os.Lstat(update.Target)
	if err != nil || !info.Mode().IsRegular() || os.Geteuid() == 0 {
		return errors.New("The running executable is not a user-installed Linux host.")
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid != uint32(os.Geteuid()) {
		return errors.New("The running executable belongs to a different account.")
	}
	dir := linuxUpdateDir(update.Target)
	if err := os.Mkdir(dir, 0o700); err != nil {
		return fmt.Errorf("prepare Linux update: %w", err)
	}
	keep := false
	defer func() {
		if !keep {
			cleanLinuxUpdate(dir)
		}
	}()
	staged := linuxStagePath(dir)
	if err := extractLinuxUpdate(asset.Path, staged); err != nil {
		return err
	}
	if err := inspectLinuxUpdate(staged, update); err != nil {
		return err
	}
	release, idle := a.web.HoldRunsForUpdate()
	if !idle {
		updater.RecordStall(update.Data, update.From, update.Version, "run_in_progress")
		return errors.New("The update waits for the run to end.")
	}
	defer func() {
		if !keep {
			release()
		}
	}()
	backup := linuxBackupPath(dir)
	if err := os.Link(update.Target, backup); err != nil {
		return fmt.Errorf("back up the installed host: %w", err)
	}
	if err := startLinuxUpdateHelper(update, backup); err != nil {
		return err
	}
	// The helper still waits for this process to exit. A failure to replace the
	// executable leaves the old process and binary in place.
	if err := os.Rename(staged, update.Target); err != nil {
		return fmt.Errorf("replace the installed host: %w", err)
	}
	keep = true
	request()
	return nil
}

func startLinuxUpdateHelper(update linuxUpdate, backup string) error {
	command := exec.Command(backup, linuxUpdateHelper)
	if update.Unit != "" {
		// Keep the handoff outside the app's service cgroup. An ordinary service
		// stop otherwise terminates the helper along with the old main process.
		command = exec.Command("/usr/bin/systemd-run", "--user", "--quiet", "--wait", "--pipe", "--collect",
			"--unit=agentb-update-"+strconv.Itoa(update.Parent), backup, linuxUpdateHelper)
	} else {
		// The new headless host prints its fresh browser-session URL to the
		// original console, while stdout here is reserved for the helper ACK.
		command.ExtraFiles = []*os.File{os.Stdout, os.Stderr}
	}
	command.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	handoff, err := json.Marshal(update)
	if err != nil {
		return err
	}
	command.Stdin = strings.NewReader(string(handoff))
	ack, err := command.StdoutPipe()
	if err != nil {
		return err
	}
	defer ack.Close()
	if err := command.Start(); err != nil {
		return fmt.Errorf("start the Linux update helper: %w", err)
	}
	result := make(chan error, 1)
	go func() {
		var ready [1]byte
		_, err := io.ReadFull(ack, ready[:])
		if err == nil && ready[0] != 1 {
			err = errors.New("update helper did not acknowledge")
		}
		result <- err
	}()
	go func() { _ = command.Wait() }()
	select {
	case err := <-result:
		return err
	case <-time.After(updater.InstallOutcomeTimeout):
		return errors.New("The Linux update helper did not start.")
	}
}

func writePortableReady(data string) {
	executable, err := os.Executable()
	if err != nil {
		return
	}
	dir := linuxUpdateDir(executable)
	if executable == linuxDesktopExecutable {
		dir = linuxDesktopUpdateDir(data)
	}
	if _, err := os.Stat(linuxBackupPath(dir)); err != nil {
		return
	}
	build := buildinfo.Current()
	body, _ := json.Marshal(struct{ Version, Commit string }{build.Tag, build.Commit})
	if err := os.WriteFile(linuxReadyPath(dir), body, 0o600); err != nil {
		log.Printf("Linux update step=ready class=write")
	}
}

func linuxReady(dir string, update linuxUpdate) bool {
	var ready struct{ Version, Commit string }
	raw, err := os.ReadFile(linuxReadyPath(dir))
	return err == nil && json.Unmarshal(raw, &ready) == nil && ready.Version == update.Version && ready.Commit == update.Commit
}

func runPortableUpdateHelper() bool {
	if runLinuxPackageHelper() {
		return true
	}
	if len(os.Args) != 2 || os.Args[1] != linuxUpdateHelper {
		return false
	}
	var update linuxUpdate
	executable, err := os.Executable()
	if err != nil || os.Geteuid() == 0 ||
		json.NewDecoder(io.LimitReader(os.Stdin, 64<<10)).Decode(&update) != nil ||
		update.ParentStart == 0 || !hostplatform.ProcessRunning(update.Parent, update.ParentStart) ||
		update.Unit == "" && os.Getppid() != update.Parent {
		return true
	}
	expected := linuxBackupPath(linuxUpdateDir(update.Target))
	if update.Desktop {
		if update.Target != linuxDesktopExecutable || update.Unit != "" {
			return true
		}
		expected = linuxDesktopExecutable
	}
	if executable != expected {
		return true
	}
	if _, err := os.Stdout.Write([]byte{1}); err == nil {
		finish := finishLinuxUpdate
		if update.Desktop {
			finish = finishLinuxDesktopUpdate
		}
		if err := finish(update); err != nil {
			log.Printf("Linux update step=restart class=failed")
		}
	}
	return true
}

func (u linuxUpdate) failure(phase, class, message string) {
	updater.RecordPortableFailure(u.Data, u.From, u.Version, phase, class, message, u.Started)
}

// Inspect the child before cleanup. Killing it ourselves would otherwise
// make an unresponsive process indistinguishable from one that exited.
func linuxRestartClass(child *exec.Cmd, launchErr error) string {
	switch {
	case errors.Is(launchErr, os.ErrPermission):
		return "access"
	case errors.Is(launchErr, os.ErrNotExist):
		return "settings"
	case errors.Is(launchErr, context.DeadlineExceeded):
		return "timeout"
	case launchErr != nil:
		return "process_exit"
	case child != nil && child.Process != nil && !hostplatform.ProcessRunning(child.Process.Pid, 0):
		return "process_exit"
	default:
		// A systemd service has no child handle. Only the absence of
		// its ready signal is known at the deadline.
		return "timeout"
	}
}

func finishLinuxUpdate(update linuxUpdate) error {
	dir := linuxUpdateDir(update.Target)
	deadline := time.Now().Add(updater.InstallOutcomeTimeout)
	for hostplatform.ProcessRunning(update.Parent, update.ParentStart) && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
	}
	if hostplatform.ProcessRunning(update.Parent, update.ParentStart) {
		if err := os.Rename(linuxBackupPath(dir), update.Target); err != nil {
			update.failure("stopping the running application", "timeout", "The previous Linux host did not shut down and its executable could not be restored.")
			return err
		}
		update.failure("stopping the running application", "timeout", "The previous Linux host did not shut down. Its executable was restored.")
		cleanLinuxUpdate(dir)
		return nil
	}
	var stdout, stderr *os.File
	if update.Unit == "" {
		stdout, stderr = linuxUpdateOutput()
		defer stdout.Close()
		defer stderr.Close()
	}
	start := func() (*exec.Cmd, error) {
		if update.Unit != "" {
			ctx, cancel := context.WithTimeout(context.Background(), updater.InstallOutcomeTimeout)
			defer cancel()
			return nil, exec.CommandContext(ctx, "/usr/bin/systemctl", "--user", "start", update.Unit).Run()
		}
		child := exec.Command(update.Target, update.Args...)
		child.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		child.Stdout, child.Stderr = stdout, stderr
		if err := child.Start(); err != nil {
			return nil, err
		}
		return child, nil
	}
	child, launchErr := start()
	if launchErr == nil {
		for time.Now().Before(deadline) {
			if linuxReady(dir, update) {
				updater.RecordPortableOutcome(update.Data, update.Version, "")
				updater.RecordAttempt(update.Data, "update", "finished", update.From, update.Version, "ok", "", update.Started)
				if child != nil {
					_ = child.Process.Release()
				}
				cleanLinuxUpdate(dir)
				return nil
			}
			time.Sleep(250 * time.Millisecond)
		}
	}
	class := linuxRestartClass(child, launchErr)
	if child != nil {
		_ = child.Process.Kill()
		_ = child.Wait()
	}
	if update.Unit != "" {
		ctx, cancel := context.WithTimeout(context.Background(), updater.InstallOutcomeTimeout)
		err := exec.CommandContext(ctx, "/usr/bin/systemctl", "--user", "stop", update.Unit).Run()
		cancel()
		if err != nil {
			update.failure("restarting", class, "The updated Linux service did not become ready and could not be stopped for recovery.")
			return err
		}
	}
	if err := os.Rename(linuxBackupPath(dir), update.Target); err != nil {
		update.failure("restarting", class, "The previous Linux host could not be restored.")
		return err
	}
	failure := "The new Linux host did not become ready. The previous version was restored."
	update.failure("restarting", class, failure)
	old, err := start()
	if old != nil {
		_ = old.Process.Release()
	}
	cleanLinuxUpdate(dir)
	return err
}

func linuxUpdateOutput() (*os.File, *os.File) {
	return os.NewFile(3, "previous-out"), os.NewFile(4, "previous-err")
}
