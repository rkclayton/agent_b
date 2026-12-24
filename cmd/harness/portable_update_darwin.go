package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/url"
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
	"harness/internal/updater"
)

const macUpdateHelper = "mac-update-helper"

var macRestart struct {
	sync.RWMutex
	request func()
}

func registerPortableRestart(request func()) {
	macRestart.Lock()
	macRestart.request = request
	macRestart.Unlock()
}

type macUpdate struct {
	Target, Job, Data, Version, Commit, From string
	Args                                     []string
	Parent                                   int
	Started                                  time.Time
}

func macUpdateTarget(executable string) (string, bool) {
	bundle := filepath.Dir(filepath.Dir(filepath.Dir(executable)))
	if filepath.Ext(bundle) == ".app" && executable == filepath.Join(bundle, "Contents", "MacOS", "agentb") {
		return bundle, true
	}
	return executable, false
}

func (a *harnessApp) configurePortableUpdater(options *updater.Options) bool {
	a.cleanup(a.web.Close)
	key, _ := hex.DecodeString(buildinfo.PortableReleaseKey)
	kind, extension := "headless", ""
	executable, _ := os.Executable()
	target, desktop := macUpdateTarget(executable)
	if desktop {
		kind, extension = "desktop", ".zip"
	}
	options.Portable = &updater.PortableTarget{
		Platform: "macos", Arch: runtime.GOARCH, Kind: kind, PublicKey: key,
		File: "agentb-macos-" + kind + "-" + runtime.GOARCH + extension,
	}
	fixture := macUpdateFixture(options.LatestURL)
	options.ApplyPortable = func(asset updater.PortableAsset) error {
		job, err := macUpdateJob(executable, desktop, fixture)
		if err != nil {
			return err
		}
		return a.stageMacUpdate(asset, macUpdate{
			Target: target, Job: job, Data: options.DataRoot, Version: asset.Version, Commit: asset.Commit,
			From: buildinfo.Tag, Args: os.Args[1:], Parent: os.Getpid(), Started: time.Now(),
		}, executable, fixture)
	}
	return true
}

func macUpdateFixture(raw string) bool {
	feed, err := url.Parse(raw)
	return buildinfo.PortableUpdateFixture == "true" && err == nil && feed.Scheme == "http" && net.ParseIP(feed.Hostname()).IsLoopback()
}

func macUpdateJob(executable string, desktop, fixture bool) (string, error) {
	if desktop {
		return "", nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	label := "com.agentb.host"
	path := filepath.Join(home, "Library", "Application Support", "agentb", "bin", "agentb")
	if fixture {
		label += ".update-test"
		path = filepath.Join(home, "agentb-m8-check", "bin", "agentb")
	}
	if executable != path {
		return "", errors.New("install the macOS launch agent to update this host")
	}
	job := fmt.Sprintf("gui/%d/%s", os.Getuid(), label)
	output, err := exec.Command("/bin/launchctl", "print", job).Output()
	if err != nil || !strings.Contains(string(output), "\n\tprogram = "+executable+"\n") ||
		!strings.Contains(string(output), "\n\tpid = "+strconv.Itoa(os.Getpid())+"\n") {
		return "", errors.New("the installed launch agent does not own this process")
	}
	return job, nil
}

func macUpdateDir(target string) string {
	return filepath.Join(filepath.Dir(target), "."+filepath.Base(target)+".update")
}

func (a *harnessApp) stageMacUpdate(asset updater.PortableAsset, update macUpdate, executable string, fixture bool) error {
	macRestart.RLock()
	request := macRestart.request
	macRestart.RUnlock()
	if request == nil {
		return errors.New("the app is still starting")
	}
	dir := macUpdateDir(update.Target)
	if err := os.Mkdir(dir, 0o700); err != nil {
		return fmt.Errorf("prepare update staging: %w", err)
	}
	keep := false
	defer func() {
		if !keep {
			_ = os.RemoveAll(dir)
		}
	}()
	staged := filepath.Join(dir, filepath.Base(update.Target))
	stagedExecutable := staged
	if update.Job == "" {
		// Archives reach this point only after the pinned manifest authenticated their bytes.
		if err := exec.Command("/usr/bin/ditto", "-x", "-k", asset.Path, dir).Run(); err != nil {
			return errors.New("the desktop update archive could not be opened")
		}
		staged = filepath.Join(dir, "Agent_b.app")
		stagedExecutable = filepath.Join(staged, "Contents", "MacOS", "agentb")
		if !fixture {
			if err := exec.Command("/usr/bin/codesign", "--verify", "--deep", "--strict", staged).Run(); err != nil {
				return errors.New("the desktop application signature could not be verified")
			}
		}
	} else if err := copyMacExecutable(asset.Path, staged); err != nil {
		return err
	}
	if err := inspectMacUpdate(stagedExecutable, update); err != nil {
		return err
	}
	command := exec.Command(executable, macUpdateHelper)
	command.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	handoff, err := command.StdinPipe()
	if err != nil {
		return err
	}
	defer handoff.Close()
	ack, err := command.StdoutPipe()
	if err != nil {
		return err
	}
	defer ack.Close()
	if err := command.Start(); err != nil {
		return fmt.Errorf("start the update helper: %w", err)
	}
	helperDone := make(chan struct{})
	defer func() {
		go func() {
			_ = command.Wait()
			close(helperDone)
		}()
	}()
	release, idle := a.web.HoldRunsForUpdate()
	if !idle {
		updater.RecordStall(update.Data, update.From, update.Version, "run_in_progress")
		return errors.New("the update waits for the run to end")
	}
	restarting := false
	defer func() {
		if !restarting {
			release()
		}
	}()
	backup := filepath.Join(dir, "previous")
	if update.Job != "" {
		err = os.Link(update.Target, backup)
	} else {
		err = os.Rename(update.Target, backup)
	}
	if err != nil {
		return fmt.Errorf("back up the installed app: %w", err)
	}
	if err := os.Rename(staged, update.Target); err != nil {
		if update.Job == "" {
			if restoreErr := os.Rename(backup, update.Target); restoreErr != nil {
				keep = true
				return fmt.Errorf("restore the installed app: %w", restoreErr)
			}
		}
		return fmt.Errorf("replace the installed app: %w", err)
	}
	err = json.NewEncoder(handoff).Encode(update)
	_ = handoff.Close()
	if err == nil {
		var received [1]byte
		_, err = io.ReadFull(ack, received[:])
	}
	if err != nil {
		if restoreErr := restoreMacUpdate(update); restoreErr != nil {
			keep = true
			return restoreErr
		}
		return errors.New("the update helper could not take over")
	}
	keep = true
	restarting = true
	go func() {
		<-helperDone
		release()
	}()
	request()
	return nil
}

func copyMacExecutable(source, target string) error {
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer input.Close()
	output, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o700)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(output, input)
	return errors.Join(copyErr, output.Sync(), output.Close())
}

func inspectMacUpdate(executable string, update macUpdate) error {
	ctx, cancel := context.WithTimeout(context.Background(), updater.InstallOutcomeTimeout)
	defer cancel()
	body, err := exec.CommandContext(ctx, executable, "--version").Output()
	var identity buildinfo.Info
	if err != nil || json.Unmarshal(body, &identity) != nil || identity.Tag != update.Version || identity.Commit != update.Commit {
		return errors.New("the application build does not match the signed release")
	}
	return nil
}

type macUpdateReady struct{ Version, Commit string }

func writePortableReady(_ string) {
	executable, err := os.Executable()
	if err != nil {
		return
	}
	target, _ := macUpdateTarget(executable)
	dir := macUpdateDir(target)
	if _, err := os.Stat(filepath.Join(dir, "previous")); err != nil {
		return
	}
	build := buildinfo.Current()
	ready, _ := json.Marshal(macUpdateReady{build.Tag, build.Commit})
	if err := os.WriteFile(filepath.Join(dir, "ready"), ready, 0o600); err != nil {
		log.Printf("record update readiness: %v", err)
	}
}

func runPortableUpdateHelper() bool {
	if len(os.Args) != 2 || os.Args[1] != macUpdateHelper {
		return false
	}
	update := macUpdate{}
	if json.NewDecoder(io.LimitReader(os.Stdin, 64<<10)).Decode(&update) != nil || update.Parent != os.Getppid() {
		return true
	}
	executable, err := os.Executable()
	if err != nil {
		return true
	}
	target, desktop := macUpdateTarget(executable)
	if update.Target != target || desktop != (update.Job == "") {
		return true
	}
	if _, err := os.Stdout.Write([]byte{1}); err == nil {
		if err := finishMacUpdate(update, executable); err != nil {
			log.Printf("finish update: %v", err)
		}
	}
	return true
}

func finishMacUpdate(update macUpdate, executable string) error {
	dir := macUpdateDir(update.Target)
	deadline := time.Now().Add(updater.InstallOutcomeTimeout)
	for macProcessRunning(update.Parent) && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
	}
	failure := ""
	var child *exec.Cmd
	if macProcessRunning(update.Parent) {
		failure = "timed out waiting for the old application to close"
	} else if update.Job == "" {
		child = exec.Command(executable, update.Args...)
		if err := child.Start(); err != nil {
			child = nil
			failure = "the new application could not start"
		}
	}
	if failure == "" {
		for time.Now().Before(deadline) {
			var ready macUpdateReady
			raw, err := os.ReadFile(filepath.Join(dir, "ready"))
			if err == nil && json.Unmarshal(raw, &ready) == nil && ready.Version == update.Version && ready.Commit == update.Commit {
				updater.RecordPortableOutcome(update.Data, update.Version, "")
				updater.RecordAttempt(update.Data, "update", "finished", update.From, update.Version, "ok", "", update.Started)
				if child != nil {
					_ = child.Process.Release()
				}
				return os.RemoveAll(dir)
			}
			time.Sleep(250 * time.Millisecond)
		}
		failure = "timed out waiting for the new application to become ready"
	}
	if child != nil {
		_ = child.Process.Kill()
		_ = child.Wait()
	}
	if err := restoreMacUpdate(update); err != nil {
		updater.RecordPortableOutcome(update.Data, update.Version, "the previous application could not be restored")
		return err
	}
	updater.RecordPortableOutcome(update.Data, update.Version, failure+"; the previous version was restored")
	updater.RecordAttempt(update.Data, "update", "restarting", update.From, update.Version, "failed", failure, update.Started)
	if !macProcessRunning(update.Parent) {
		if update.Job != "" {
			if err := exec.Command("/bin/launchctl", "kickstart", "-k", update.Job).Run(); err != nil {
				return err
			}
		} else {
			old := exec.Command(executable, update.Args...)
			if err := old.Start(); err != nil {
				return err
			}
			_ = old.Process.Release()
		}
	}
	return os.RemoveAll(dir)
}

func macProcessRunning(pid int) bool {
	return syscall.Kill(pid, 0) == nil
}

func restoreMacUpdate(update macUpdate) error {
	dir := macUpdateDir(update.Target)
	if update.Job == "" {
		if err := os.Rename(update.Target, filepath.Join(dir, "failed.app")); err != nil {
			return err
		}
	}
	return os.Rename(filepath.Join(dir, "previous"), update.Target)
}
