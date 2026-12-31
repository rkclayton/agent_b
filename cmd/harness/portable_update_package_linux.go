package main

import (
	"bytes"
	"context"
	"encoding/binary"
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
	"strings"
	"syscall"
	"time"

	"harness/internal/buildinfo"
	"harness/internal/hostplatform"
	"harness/internal/updater"
)

const (
	linuxDesktopExecutable = "/usr/bin/agentb-desktop"
	linuxPackageHelper     = "linux-package-update"
	linuxPackageProofLimit = 2 << 20
)

func linuxDesktopTarget() updater.PortableTarget {
	key, _ := hex.DecodeString(buildinfo.PortableReleaseKey)
	return updater.PortableTarget{Platform: "linux", Arch: runtime.GOARCH, Kind: "desktop", File: "agentb-desktop-" + runtime.GOARCH + ".deb", PublicKey: key}
}

// The package installer accepts bytes through a pipe. It never opens a
// caller-supplied path with elevated authority.
func linuxPackageFixture(source string) bool {
	feed, err := url.Parse(source)
	return buildinfo.PortableUpdateFixture == "true" && err == nil && feed.Scheme == "http" && net.ParseIP(feed.Hostname()).IsLoopback()
}

func installLinuxDesktopPackage(ctx context.Context, asset updater.PortableAsset, fixture bool) error {
	proof, err := json.Marshal(asset.Proof)
	if err != nil || len(proof) > linuxPackageProofLimit {
		return errors.New("The signed package proof could not be prepared.")
	}
	file, err := os.Open(asset.Path)
	if err != nil {
		return err
	}
	defer file.Close()
	header := binary.BigEndian.AppendUint32(nil, uint32(len(proof)))
	command := exec.CommandContext(ctx, "/usr/bin/pkexec", linuxDesktopExecutable, linuxPackageHelper)
	if fixture {
		// Isolated hosted acceptance builds have no graphical authorization
		// agent. The installed root worker still verifies the proof and bytes.
		command = exec.CommandContext(ctx, "/usr/bin/sudo", "-n", linuxDesktopExecutable, linuxPackageHelper)
	}
	command.Stdin = io.MultiReader(bytes.NewReader(header), bytes.NewReader(proof), file)
	_, err = command.Output()
	return linuxPackageResult(err, fixture)
}

func linuxPackageResult(err error, fixture bool) error {
	if err == nil {
		return nil
	}
	if !fixture && errors.Is(err, os.ErrNotExist) {
		return &updater.InstallFailure{Class: "settings", Message: "Install pkexec and try the desktop update again."}
	}
	var exit *exec.ExitError
	if errors.Is(err, os.ErrPermission) || errors.As(err, &exit) && (exit.ExitCode() == 126 || exit.ExitCode() == 127) {
		return &updater.InstallFailure{Class: "access", Message: "System authorization was not granted. The running app is still open."}
	}
	if exit != nil && exit.ExitCode() == 2 {
		return &updater.InstallFailure{Class: "process_exit", Message: "The package could not be verified by the system installer."}
	}
	return &updater.InstallFailure{Class: "process_exit", Message: "The system could not install the desktop package."}
}

func runLinuxPackageHelper() bool {
	if len(os.Args) != 2 || os.Args[1] != linuxPackageHelper {
		return false
	}
	executable, err := os.Executable()
	if err != nil || executable != linuxDesktopExecutable || os.Geteuid() != 0 || !hostplatform.NativeWindow {
		os.Exit(2)
	}
	if err := applyVerifiedLinuxPackage(os.Stdin); err != nil {
		log.Print("Linux desktop update step=package class=refused")
		var installer *exec.ExitError
		if errors.As(err, &installer) {
			os.Exit(3)
		}
		os.Exit(2)
	}
	return true
}

func applyVerifiedLinuxPackage(input io.Reader) error {
	var length [4]byte
	if _, err := io.ReadFull(input, length[:]); err != nil {
		return err
	}
	size := binary.BigEndian.Uint32(length[:])
	if size == 0 || size > linuxPackageProofLimit {
		return errors.New("invalid package proof length")
	}
	raw := make([]byte, size)
	if _, err := io.ReadFull(input, raw); err != nil {
		return err
	}
	var proof updater.PortableProof
	if err := json.Unmarshal(raw, &proof); err != nil {
		return err
	}
	// MkdirTemp creates an owner-only directory. The unprivileged app cannot
	// swap or rewrite the file between verification and dpkg's open.
	dir, err := os.MkdirTemp("/var/tmp", "agentb-verified-package-")
	if err != nil {
		return err
	}
	defer os.Remove(dir)
	path := filepath.Join(dir, "agentb.deb")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer os.Remove(path)
	target := linuxDesktopTarget()
	version, _, verifyErr := target.StageAuthorizedPackage(proof, buildinfo.Current().Tag, file, input)
	if err := errors.Join(verifyErr, file.Close()); err != nil {
		return err
	}
	meta, err := exec.Command("/usr/bin/dpkg-deb", "--field", path, "Package", "Version", "Architecture").Output()
	if err != nil {
		return errors.New("invalid Debian package metadata")
	}
	fields := make(map[string]string)
	for _, line := range strings.Split(string(meta), "\n") {
		if name, value, ok := strings.Cut(line, ":"); ok {
			fields[name] = strings.TrimSpace(value)
		}
	}
	if fields["Package"] != "agentb-desktop" || fields["Version"] != strings.TrimPrefix(version, "v") || fields["Architecture"] != runtime.GOARCH {
		return errors.New("Debian package identity differs from the signed release")
	}
	return exec.Command("/usr/bin/dpkg", "--install", path).Run()
}

func (a *harnessApp) stageLinuxDesktopUpdate(asset updater.PortableAsset, update linuxUpdate, fixture bool) error {
	if update.Target != linuxDesktopExecutable {
		return errors.New("Install the Linux desktop package to update this app.")
	}
	linuxRestart.RLock()
	request := linuxRestart.request
	linuxRestart.RUnlock()
	if request == nil {
		return errors.New("The app is still starting.")
	}
	dir := linuxDesktopUpdateDir(update.Data)
	if err := os.Mkdir(dir, 0o700); err != nil {
		return errors.New("The desktop restart could not be prepared.")
	}
	restarting := false
	defer func() {
		if !restarting {
			cleanLinuxUpdate(dir)
		}
	}()
	// Keep the running, previously installed executable so a startup failure
	// after dpkg commits can still bring the user's previous version back.
	if err := copyLinuxDesktopExecutable(linuxBackupPath(dir)); err != nil {
		return err
	}
	release, idle := a.web.HoldRunsForUpdate()
	if !idle {
		updater.RecordStall(update.Data, update.From, update.Version, "run_in_progress")
		return errors.New("The update waits for the run to end.")
	}
	defer func() {
		if !restarting {
			release()
		}
	}()
	if err := installLinuxDesktopPackage(context.Background(), asset, fixture); err != nil {
		return err
	}
	if err := inspectLinuxUpdate(update.Target, update); err != nil {
		return err
	}
	update.Desktop = true
	if err := startLinuxUpdateHelper(update, update.Target); err != nil {
		return fmt.Errorf("prepare desktop restart: %w", err)
	}
	restarting = true
	request()
	return nil
}

func linuxDesktopUpdateDir(data string) string {
	return filepath.Join(data, "updates", "desktop-restart")
}

func copyLinuxDesktopExecutable(target string) error {
	input, err := os.Open("/proc/self/exe")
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

// The desktop package manager has already committed the verified update when
// the helper starts. The helper runs at the user's privilege and starts the
// same installed app with the same arguments after the old one has closed.
func finishLinuxDesktopUpdate(update linuxUpdate) error {
	dir := linuxDesktopUpdateDir(update.Data)
	deadline := time.Now().Add(updater.InstallOutcomeTimeout)
	for hostplatform.ProcessRunning(update.Parent, update.ParentStart) && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
	}
	if hostplatform.ProcessRunning(update.Parent, update.ParentStart) {
		cleanLinuxUpdate(dir)
		update.failure("stopping the running application", "timeout", "The previous desktop app did not close. Reopen the app to finish the update.")
		return errors.New("the previous desktop app did not close")
	}
	child := exec.Command(update.Target, update.Args...)
	child.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	stdout, stderr := linuxUpdateOutput()
	defer stdout.Close()
	defer stderr.Close()
	child.Stdout, child.Stderr = stdout, stderr
	launchErr := child.Start()
	if launchErr == nil {
		for time.Now().Before(deadline) {
			if linuxReady(dir, update) {
				_ = child.Process.Release()
				updater.RecordPortableOutcome(update.Data, update.Version, "")
				updater.RecordAttempt(update.Data, "update", "finished", update.From, update.Version, "ok", "", update.Started)
				cleanLinuxUpdate(dir)
				return nil
			}
			time.Sleep(250 * time.Millisecond)
		}
	}
	class := linuxRestartClass(child, launchErr)
	if launchErr == nil {
		_ = child.Process.Kill()
		_ = child.Wait()
	}
	previous := exec.Command(linuxBackupPath(dir), append(update.Args, "--data-root", update.Data)...)
	previous.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	previous.Stdout, previous.Stderr = stdout, stderr
	if err := previous.Start(); err != nil {
		update.failure("restarting", class, "The updated desktop app could not start. The previous app is saved for recovery.")
		return err
	}
	_ = previous.Process.Release()
	update.failure("restarting", class, "The updated desktop app did not become ready. The previous version was restarted.")
	return nil
}
