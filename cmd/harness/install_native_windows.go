//go:build windows

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"harness/internal/buildinfo"
	"harness/internal/quietproc"
	"harness/internal/runner"
	"harness/internal/updater"
)

func runNativePerUserInstall(source string, arguments []string, dataRoot string, log *installLog) (_ bool, resultErr error) {
	appendProgress(dataRoot, installProgress{Phase: "checking the candidate", Text: "Checking the candidate"})
	if err := verifyNativeCandidate(source); err != nil {
		return false, err
	}
	local := installerArgument(arguments, "OperatorLocalAppData", os.Getenv("LOCALAPPDATA"))
	expectedApplication := filepath.Join(local, "Programs", "Agent_b")
	expectedData := filepath.Join(local, "Agent_b")
	expectedWorkspace := filepath.Join(local, "Agent_b-workspace")
	application := installerArgument(arguments, "ApplicationDirectory", expectedApplication)
	data := installerArgument(arguments, "DataDirectory", expectedData)
	workspace := installerArgument(arguments, "WorkspaceDirectory", expectedWorkspace)
	nativeTestMode := installerFlagPresent(arguments, "NativeTestMode")
	if !nativeTestMode {
		if !strings.EqualFold(filepath.Clean(application), filepath.Clean(expectedApplication)) {
			return false, fmt.Errorf("ApplicationDirectory must be the canonical per-user LocalAppData location: %s", expectedApplication)
		}
		if !strings.EqualFold(filepath.Clean(data), filepath.Clean(expectedData)) {
			return false, fmt.Errorf("DataDirectory must be the launching user's LocalAppData Agent_b directory: %s", expectedData)
		}
		if !strings.EqualFold(filepath.Clean(workspace), filepath.Clean(expectedWorkspace)) {
			return false, fmt.Errorf("WorkspaceDirectory must be the canonical per-user LocalAppData location: %s", expectedWorkspace)
		}
	}
	operatorSID, err := installOperatorSID(currentTokenSID, func() (string, error) { return "", fmt.Errorf("name lookup is forbidden") })
	if err != nil {
		return false, fmt.Errorf("read process-token user SID: %w", err)
	}
	if supplied := installerArgument(arguments, "OperatorSid", ""); supplied != "" && !strings.EqualFold(supplied, operatorSID) {
		return false, fmt.Errorf("installation refused: user SID %s differs from process token %s", supplied, operatorSID)
	}
	appendProgress(dataRoot, installProgress{Phase: "stopping the running application", Text: "Stopping the application"})
	stopped, err := stopNativeInstalledProcess(application, data, log)
	if err != nil {
		return false, err
	}
	if stopped {
		oldVersion := currentDisplayVersion(application)
		defer func() {
			if resultErr != nil {
				log.printf("RESTART VERSION: %s", oldVersion)
				log.printf("RESTART REASON: installation failure")
			}
		}()
	}
	log.printf("RELAUNCH REQUIRED: %s", map[bool]string{true: "yes", false: "no"}[stopped])
	version := strings.TrimPrefix(currentDisplayVersion(source), "v")
	plan := nativeInstallPlan{Source: source, Application: application, Data: data, Workspace: workspace,
		StartMenu: installerArgument(arguments, "StartMenuDirectory", filepath.Join(os.Getenv("APPDATA"), "Microsoft", "Windows", "Start Menu", "Programs")),
		SendTo:    installerArgument(arguments, "SendToDirectory", filepath.Join(os.Getenv("APPDATA"), "Microsoft", "Windows", "SendTo")),
		Registry:  installerArgument(arguments, "UninstallRegistryPath", `HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\Agent_b`),
		Version:   version, OperatorSID: operatorSID}
	if nativeTestMode && !strings.HasPrefix(strings.ToLower(plan.Registry), `hkcu:\software\agent_b-installer-test-`) {
		return false, fmt.Errorf("NativeTestMode registry must be beneath HKCU:\\Software\\Agent_b-Installer-Test-*")
	}
	platform := nativeInstallPlatform{shortcut: writeShellLink, register: func(values map[string]any) error {
		appendProgress(data, installProgress{Phase: "registering the application", Text: "Registering the application"})
		return writeUninstallRegistration(plan.Registry, values)
	}, secure: secureInstallDirectory, refreshIcons: func() {
		refreshShellIcons()
		log.printf("Windows icon cache notified once.")
	}}
	policy := effectiveExecutionPolicy()
	log.printf("execution policy: %s from %s", policy.Policy, policy.Scope)
	policyPath := filepath.Join(data, "execution-policy.txt")
	if policy.BlocksScripts {
		message := fmt.Sprintf("Windows policy on this machine disables PowerShell scripts (%s, set by %s)", policy.Policy, policy.Scope)
		log.printf("%s", message)
		if err := os.MkdirAll(data, 0o700); err != nil {
			return false, err
		}
		if err := os.WriteFile(policyPath, []byte(message+"\n"), 0o600); err != nil {
			return false, fmt.Errorf("record execution policy: %w", err)
		}
	} else if err := os.Remove(policyPath); err != nil && !os.IsNotExist(err) {
		return false, fmt.Errorf("clear execution policy record: %w", err)
	}
	appendProgress(data, installProgress{Phase: "copying the application", Text: "Application: " + application})
	if err := installPerUserNative(plan, platform); err != nil {
		return stopped, describeNativeInstallFailure(err)
	}
	// Preserve his enabled/disabled choice while replacing an existing script entry.
	if !nativeTestMode {
		key, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Run`, registry.QUERY_VALUE|registry.SET_VALUE)
		if err == nil {
			if _, _, readErr := key.GetStringValue("Agent_b"); readErr == nil {
				command := fmt.Sprintf(`"%s" -installed-launch -at-logon -config "%s" -app-root "%s" -data-root "%s"`, filepath.Join(application, "Agent_b.exe"), filepath.Join(data, "harness.json"), application, data)
				err = key.SetStringValue("Agent_b", command)
			}
			key.Close()
			if err != nil {
				return stopped, fmt.Errorf("update sign-in launcher: %w", err)
			}
		}
	}
	log.printf("INSTALLATION COMPLETE")
	return stopped, nil
}

func effectiveExecutionPolicy() executionPolicyState {
	values := map[string]string{"Process": os.Getenv("PSExecutionPolicyPreference")}
	for scope, item := range map[string]struct {
		root registry.Key
		path string
		gpo  bool
	}{
		"MachinePolicy": {registry.LOCAL_MACHINE, `SOFTWARE\Policies\Microsoft\Windows\PowerShell`, true},
		"UserPolicy":    {registry.CURRENT_USER, `SOFTWARE\Policies\Microsoft\Windows\PowerShell`, true},
		"CurrentUser":   {registry.CURRENT_USER, `SOFTWARE\Microsoft\PowerShell\1\ShellIds\Microsoft.PowerShell`, false},
		"LocalMachine":  {registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\PowerShell\1\ShellIds\Microsoft.PowerShell`, false},
	} {
		key, err := registry.OpenKey(item.root, item.path, registry.QUERY_VALUE|registry.WOW64_64KEY)
		if err != nil {
			continue
		}
		if item.gpo {
			if enabled, _, err := key.GetIntegerValue("EnableScripts"); err == nil && enabled == 0 {
				values[scope] = "Restricted"
			} else if err == nil {
				values[scope], _, _ = key.GetStringValue("ExecutionPolicy")
			}
		} else {
			values[scope], _, _ = key.GetStringValue("ExecutionPolicy")
		}
		key.Close()
	}
	return resolveExecutionPolicy(values)
}
func currentTokenSID() (string, error) {
	token := windows.GetCurrentProcessToken()
	user, err := token.GetTokenUser()
	if err != nil {
		return "", err
	}
	return user.User.Sid.String(), nil
}
func secureInstallDirectory(path, sid string, _ bool) error {
	descriptor, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;" + sid + ")(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)")
	if err != nil {
		return err
	}
	dacl, _, err := descriptor.DACL()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
}
func refreshShellIcons() {
	shell32 := windows.NewLazySystemDLL("shell32.dll")
	shell32.NewProc("SHChangeNotify").Call(0x08000000, 0, 0, 0)
}
func writeUninstallRegistration(path string, values map[string]any) error {
	path = strings.TrimPrefix(strings.TrimPrefix(path, `HKCU:\`), `HKEY_CURRENT_USER\`)
	key, _, err := registry.CreateKey(registry.CURRENT_USER, path, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer key.Close()
	for name, value := range values {
		switch typed := value.(type) {
		case string:
			if err := key.SetStringValue(name, typed); err != nil {
				return err
			}
		case uint32:
			if err := key.SetDWordValue(name, typed); err != nil {
				return err
			}
		default:
			return fmt.Errorf("unsupported registry value %s", name)
		}
	}
	return nil
}

type comInterface struct{ vtable **uintptr }

func comMethod(object *comInterface, index uintptr) uintptr {
	return *(*uintptr)(unsafe.Pointer(uintptr(unsafe.Pointer(object.vtable)) + index*unsafe.Sizeof(uintptr(0))))
}
func failedHRESULT(value uintptr) bool { return int32(value) < 0 }
func writeShellLink(spec shortcutSpec) error {
	if err := os.MkdirAll(filepath.Dir(spec.Path), 0o700); err != nil {
		return err
	}
	// Item 2x0: COM initialization belongs to an OS thread. Unpinned, the goroutine
	// moved between CoInitializeEx and CoCreateInstance and the install failed
	// with CO_E_NOTINITIALIZED (0x800401f0) part-way, over the top of a copy.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	ole32 := windows.NewLazySystemDLL("ole32.dll")
	coInitialize := ole32.NewProc("CoInitializeEx")
	coCreate := ole32.NewProc("CoCreateInstance")
	coUninitialize := ole32.NewProc("CoUninitialize")
	const coinitApartmentThreaded, clsctxInprocServer = 2, 1
	initialized, _, _ := coInitialize.Call(0, coinitApartmentThreaded)
	if failedHRESULT(initialized) && uint32(initialized) != 0x80010106 {
		return syscall.Errno(initialized)
	}
	if !failedHRESULT(initialized) {
		defer coUninitialize.Call()
	}
	classID := windows.GUID{Data1: 0x00021401, Data2: 0, Data3: 0, Data4: [8]byte{0xc0, 0, 0, 0, 0, 0, 0, 0x46}}
	linkID := windows.GUID{Data1: 0x000214f9, Data2: 0, Data3: 0, Data4: [8]byte{0xc0, 0, 0, 0, 0, 0, 0, 0x46}}
	var link *comInterface
	hresult, _, _ := coCreate.Call(uintptr(unsafe.Pointer(&classID)), 0, clsctxInprocServer, uintptr(unsafe.Pointer(&linkID)), uintptr(unsafe.Pointer(&link)))
	if failedHRESULT(hresult) {
		return fmt.Errorf("create shell link: HRESULT 0x%x", hresult)
	}
	defer syscall.SyscallN(comMethod(link, 2), uintptr(unsafe.Pointer(link)))
	callString := func(index uintptr, value string) error {
		pointer, err := windows.UTF16PtrFromString(value)
		if err != nil {
			return err
		}
		result, _, _ := syscall.SyscallN(comMethod(link, index), uintptr(unsafe.Pointer(link)), uintptr(unsafe.Pointer(pointer)))
		if failedHRESULT(result) {
			return fmt.Errorf("shell-link property: HRESULT 0x%x", result)
		}
		return nil
	}
	for index, value := range map[uintptr]string{20: spec.Target, 11: spec.Arguments, 9: spec.WorkingDirectory, 7: spec.Description} {
		if err := callString(index, value); err != nil {
			return err
		}
	}
	icon, err := windows.UTF16PtrFromString(strings.TrimSuffix(spec.Icon, ",0"))
	if err != nil {
		return err
	}
	if result, _, _ := syscall.SyscallN(comMethod(link, 17), uintptr(unsafe.Pointer(link)), uintptr(unsafe.Pointer(icon)), 0); failedHRESULT(result) {
		return fmt.Errorf("shell-link icon: HRESULT 0x%x", result)
	}
	persistID := windows.GUID{Data1: 0x0000010b, Data2: 0, Data3: 0, Data4: [8]byte{0xc0, 0, 0, 0, 0, 0, 0, 0x46}}
	var persist *comInterface
	if result, _, _ := syscall.SyscallN(comMethod(link, 0), uintptr(unsafe.Pointer(link)), uintptr(unsafe.Pointer(&persistID)), uintptr(unsafe.Pointer(&persist))); failedHRESULT(result) {
		return fmt.Errorf("query IPersistFile: HRESULT 0x%x", result)
	}
	defer syscall.SyscallN(comMethod(persist, 2), uintptr(unsafe.Pointer(persist)))
	path, err := windows.UTF16PtrFromString(spec.Path)
	if err != nil {
		return err
	}
	if result, _, _ := syscall.SyscallN(comMethod(persist, 6), uintptr(unsafe.Pointer(persist)), uintptr(unsafe.Pointer(path)), 1); failedHRESULT(result) {
		return fmt.Errorf("save shell link: HRESULT 0x%x", result)
	}
	// Windows keeps the letter case of a shortcut it overwrites, and the Start menu shows that name
	if err := os.Rename(spec.Path, spec.Path); err != nil {
		return fmt.Errorf("shell-link name: %w", err)
	}
	return nil
}
func stopNativeInstalledProcess(application, data string, log *installLog) (bool, error) {
	encoded, err := readMarker(filepath.Join(data, "agent_b-run.json"))
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var marker runMarker
	if json.Unmarshal(encoded, &marker) != nil || marker.PID <= 0 || marker.Created == 0 || !processRunning(marker.PID, marker.Created) {
		return false, nil
	}
	want, _ := filepath.Abs(application)
	got, _ := filepath.Abs(marker.Application)
	if !strings.EqualFold(filepath.Clean(want), filepath.Clean(got)) {
		return false, nil
	}
	name, _ := windows.UTF16PtrFromString(stopEventName(application, marker.PID))
	event, _, _ := procOpenEvent.Call(0x0002, 0, uintptr(unsafe.Pointer(name)))
	if event == 0 {
		return false, fmt.Errorf("agent_b PID %d could not be stopped through its scoped event; installation was not changed", marker.PID)
	}
	defer windows.CloseHandle(windows.Handle(event))
	if ok, _, _ := procSetEvent.Call(event); ok == 0 {
		return false, fmt.Errorf("signal agent_b PID %d", marker.PID)
	}
	log.printf("STOP REQUESTED: Agent_b PID %d through the scoped event", marker.PID)
	started := time.Now()
	deadline := time.Now().Add(15 * time.Second)
	for processRunning(marker.PID, marker.Created) && time.Now().Before(deadline) {
		time.Sleep(200 * time.Millisecond)
	}
	if processRunning(marker.PID, marker.Created) {
		if err := endNativeInstalledProcess(marker, application); err != nil {
			return false, fmt.Errorf("agent_b PID %d could not be ended after the graceful stop wait: %w; installation was not changed", marker.PID, err)
		}
		log.printf("STOP FORCED: Agent_b PID %d ended after the graceful stop signal; waited %s", marker.PID, time.Since(started).Round(time.Millisecond))
	}
	log.printf("STOP COMPLETE: Agent_b PID %d exited; waited %s for its process handle to close", marker.PID, time.Since(started).Round(time.Millisecond))
	return true, nil
}

// Retain one verified handle through termination and waiting: a reused PID must
// never become the target, even if the process exits after the graceful wait.
func endNativeInstalledProcess(marker runMarker, application string) error {
	handle, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, uint32(marker.PID))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(handle)
	var creation, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(handle, &creation, &exit, &kernel, &user); err != nil {
		return err
	}
	if marker.Created == 0 || creation.Nanoseconds() != marker.Created {
		return fmt.Errorf("run marker creation time does not match")
	}
	var image [32768]uint16
	size := uint32(len(image))
	if err := windows.QueryFullProcessImageName(handle, 0, &image[0], &size); err != nil {
		return err
	}
	if !strings.EqualFold(filepath.Clean(windows.UTF16ToString(image[:size])), filepath.Join(application, "Agent_b.exe")) {
		return fmt.Errorf("run marker application does not match process image")
	}
	state, err := windows.WaitForSingleObject(handle, 0)
	if err != nil {
		return err
	}
	if state == windows.WAIT_OBJECT_0 {
		return nil
	}
	if err := windows.TerminateProcess(handle, 1); err != nil {
		return err
	}
	state, err = windows.WaitForSingleObject(handle, 5000)
	if err != nil {
		return err
	}
	if state != windows.WAIT_OBJECT_0 {
		return fmt.Errorf("process did not exit within five seconds of termination")
	}
	return nil
}
func describeNativeInstallFailure(err error) error {
	var failure nativeFileFailure
	if !errors.As(err, &failure) {
		return err
	}
	owner := "unknown"
	if descriptor, ownerErr := windows.GetNamedSecurityInfo(failure.path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION); ownerErr == nil {
		if sid, _, sidErr := descriptor.Owner(); sidErr == nil {
			owner = sid.String()
		}
	}
	caller, callerErr := currentTokenSID()
	if callerErr != nil {
		caller = "unknown"
	}
	return fmt.Errorf("%w; owner %s; caller %s", err, owner, caller)
}

// Validate again in the detached worker before removing anything.
func recordedUninstallRoots(plan *nativeInstallPlan) error {
	const standard = "HKCU:\\Software\\Microsoft\\Windows\\CurrentVersion\\Uninstall\\Agent_b"
	fixture := strings.HasPrefix(strings.ToLower(plan.Registry), "hkcu:\\software\\agent_b-installer-test-")
	if !fixture && !strings.EqualFold(plan.Registry, standard) {
		return fmt.Errorf("unknown uninstall registration")
	}
	key, err := registry.OpenKey(registry.CURRENT_USER, plan.Registry[len("HKCU:\\"):], registry.QUERY_VALUE)
	if err != nil {
		return err
	}
	defer key.Close()
	local, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0)
	if err != nil {
		return err
	}
	for _, root := range []struct {
		field, expected string
		target          *string
	}{
		{"InstallLocation", filepath.Join(local, "Programs", "Agent_b"), &plan.Application},
		{"DataLocation", filepath.Join(local, "Agent_b"), &plan.Data},
		{"WorkspaceLocation", filepath.Join(local, "Agent_b-workspace"), &plan.Workspace},
	} {
		value, _, err := key.GetStringValue(root.field)
		if err != nil || !filepath.IsAbs(value) || value != filepath.Clean(value) ||
			(*root.target != "" && !strings.EqualFold(*root.target, value)) ||
			(!fixture && !strings.EqualFold(value, root.expected)) {
			return fmt.Errorf("uninstall refused for %s: %s", root.field, value)
		}
		// Do not follow a redirected intermediate folder into another tree.
		boundary := local
		if fixture {
			boundary = os.TempDir()
		}
		// The shell and Go can spell the same temporary directory with long
		// and 8.3 names. Require the exact directory identity in the ancestor chain.
		parent, err := os.Stat(boundary)
		if err != nil {
			return err
		}
		for p := value; ; p = filepath.Dir(p) {

			if filepath.Dir(p) == p {
				return fmt.Errorf("unexpected uninstall root %s", p)
			}
			info, err := os.Lstat(p)
			if os.IsNotExist(err) {
				continue
			}
			if err != nil {
				return err
			}
			if p != value && os.SameFile(parent, info) {
				break
			}
			if !info.IsDir() || info.Sys().(*syscall.Win32FileAttributeData).FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
				return fmt.Errorf("unsafe uninstall folder %s", p)
			}
		}
		*root.target = value
	}
	return nil
}

// Item 2x0: an uninstall run from Installed apps says once what it kept, and a
// failure says why; both were silent, so a kept data folder was a surprise later.
func runNativeUninstall(application, data, startMenu, sendTo, uninstallRegistry string, purge, quiet, worker bool, parent int) (err error) {
	defer func() {
		switch {
		case err != nil && !quiet:
			uninstallNotice("agent_b could not be uninstalled", "Windows could not finish uninstalling agent_b.", err.Error())
		case err == nil && worker && purge && !quiet:
			uninstallNotice(uninstallComplete, uninstallDeleted, "")
		case err == nil && worker && !purge:
			notice := uninstallComplete + ". " + uninstallKept + " Data folder: " + data
			log := openInstallLog(data, true)
			log.printf("UNINSTALL COMPLETE: %s", notice)
			log.close()
			if !quiet {
				uninstallNotice(uninstallComplete, uninstallKept, data)
			}
		}
	}()
	local := os.Getenv("LOCALAPPDATA")
	if strings.TrimSpace(application) == "" {
		application = filepath.Join(local, "Programs", "Agent_b")
	}
	if strings.TrimSpace(data) == "" {
		data = filepath.Join(local, "Agent_b")
	}
	if strings.TrimSpace(startMenu) == "" {
		startMenu = filepath.Join(os.Getenv("APPDATA"), "Microsoft", "Windows", "Start Menu", "Programs")
	}
	if strings.TrimSpace(sendTo) == "" {
		sendTo = filepath.Join(os.Getenv("APPDATA"), "Microsoft", "Windows", "SendTo")
	}
	if strings.TrimSpace(uninstallRegistry) == "" {
		uninstallRegistry = `HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\Agent_b`
	}
	plan := nativeInstallPlan{Application: application, Data: data, StartMenu: startMenu, SendTo: sendTo, Registry: uninstallRegistry}
	if err = recordedUninstallRoots(&plan); err != nil {
		return err
	}
	started := time.Now()
	outcome, stage := "ok", "stop-old"
	defer func() {
		if !worker && err == nil && outcome == "ok" {
			return
		}
		if worker && purge && err == nil {
			return
		} // never recreate purged data
		detail := ""
		if err != nil {
			outcome = "failed"
			detail = err.Error()
		}
		updater.RecordAttempt(data, "uninstall", stage, buildinfo.Current().Tag, "unknown", outcome, detail, started)
	}()
	if !worker {
		if !quiet {
			var confirmed bool
			confirmed, purge, err = confirmUninstall(data, plan.Workspace, nil)
			if err != nil || !confirmed {
				outcome = "cancelled"
				return err
			}
		}
		log := openInstallLog(data, true)
		defer log.close()
		if canonicalInstallRoot(application) {
			if err := runner.RequestRemoval(); err != nil {
				return err
			}
		}
		if _, err := stopNativeInstalledProcess(application, data, log); err != nil {
			return err
		}
		self, err := os.Executable()
		if err != nil {
			return err
		}
		helper := filepath.Join(os.TempDir(), fmt.Sprintf("Agent_b-uninstall-%d.exe", os.Getpid()))
		if err := copyNativeFile(self, helper); err != nil {
			return err
		}
		arguments := []string{"--uninstall-worker", "--uninstall-parent", fmt.Sprint(os.Getpid()), "--app-root", application, "--data-root", data}
		arguments = append(arguments, "--start-menu-root", startMenu, "--send-to-root", sendTo, "--uninstall-registry-path", uninstallRegistry)
		if purge {
			arguments = append(arguments, "--purge-data")
		}
		if quiet {
			arguments = append(arguments, "--quiet")
		}
		command := exec.Command(helper, arguments...)
		quietproc.Quiet(command)
		detachChild(command)
		return command.Start()
	}
	if parent > 0 {
		if handle, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(parent)); err == nil {
			_, _ = windows.WaitForSingleObject(handle, 30000)
			windows.CloseHandle(handle)
		}
	}
	if processIsElevated() && canonicalInstallRoot(application) {
		script := "$ErrorActionPreference='Stop'; $account=Get-LocalUser -Name 'agentb-svc' -ErrorAction SilentlyContinue; if($account -and $account.Description -eq 'Dedicated low-privilege account for Agent_b'){Get-NetFirewallRule -DisplayName 'AgentB-Svc-*' -ErrorAction SilentlyContinue | Remove-NetFirewallRule; Remove-LocalUser -SID $account.SID}"
		command := exec.Command(filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe"), "-NoProfile", "-NonInteractive", "-Command", script)
		quietproc.Quiet(command)
		if cleanupErr := command.Run(); cleanupErr != nil {
			log.Printf("retired account cleanup failed: %T", cleanupErr)
		}
	}
	if code := runBrokerUninstall(data); code != 3 {
		log.Printf("PC removal step=uninstall result=%d", code)
	}
	stage = "copy"
	return uninstallPerUserNative(plan, purge, func() error {
		stage = "register"
		path := strings.TrimPrefix(strings.TrimPrefix(uninstallRegistry, `HKCU:\`), `HKEY_CURRENT_USER\`)
		err := registry.DeleteKey(registry.CURRENT_USER, path)
		if err == registry.ErrNotExist {
			return nil
		}
		return err
	})
}
