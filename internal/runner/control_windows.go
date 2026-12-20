//go:build windows

package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

const settingsPath = `SOFTWARE\AgentB`

func Enabled() bool {
	key, err := registry.OpenKey(registry.CURRENT_USER, settingsPath, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer key.Close()
	value, _, err := key.GetIntegerValue("ContainedEnabled")
	return err == nil && value != 0
}

func setEnabled(enabled bool) error {
	key, _, err := registry.CreateKey(registry.CURRENT_USER, settingsPath, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer key.Close()
	var value uint32
	if enabled {
		value = 1
	}
	return key.SetDWordValue("ContainedEnabled", value)
}

func openService(access uint32) (*mgr.Service, error) {
	manager, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return nil, err
	}
	defer windows.CloseServiceHandle(manager)
	name, _ := windows.UTF16PtrFromString(ServiceName)
	handle, err := windows.OpenService(manager, name, access)
	if err != nil {
		return nil, err
	}
	return &mgr.Service{Handle: handle}, nil
}

func StartService() error {
	service, err := openService(windows.SERVICE_QUERY_STATUS | windows.SERVICE_START)
	if err != nil {
		return err
	}
	defer service.Close()
	status, err := service.Query()
	if err != nil {
		return err
	}
	if status.State == svc.Running {
		return nil
	}
	if status.State == svc.Stopped {
		if err := service.Start(); err != nil {
			return err
		}
	}
	return waitService(service, svc.Running)
}

func StopService() error {
	service, err := openService(windows.SERVICE_QUERY_STATUS | windows.SERVICE_STOP)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return nil
	}
	if err != nil {
		return err
	}
	defer service.Close()
	status, err := service.Query()
	if err != nil {
		return err
	}
	if status.State == svc.Stopped {
		return nil
	}
	if status.State != svc.StopPending {
		if _, err := service.Control(svc.Stop); err != nil {
			return err
		}
	}
	return waitService(service, svc.Stopped)
}

func Check(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	_, err := Run(ctx, Request{}, io.Discard)
	return err
}

// Enable is invoked only by a verified operator Settings save. An existing
// service starts without elevation. A new installation requests UAC once.
func EnsureStarted(ctx context.Context, account string) error {
	if err := StartService(); err != nil {
		return err
	}
	err := Check(ctx)
	if err == nil {
		return nil
	}
	if !errors.Is(err, ErrProtocolMismatch) {
		return err
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	if err := elevate([]string{"runner-update", user.User.Sid.String(), account}); err != nil {
		return err
	}
	return Check(ctx)
}

func Enable(ctx context.Context, account string) error {
	err := StartService()
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		if err := elevateInstall(account); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if err := EnsureStarted(ctx, account); err != nil {
		return err
	}
	return setEnabled(true)
}

func Disable() error {
	if err := StopService(); err != nil {
		return err
	}
	return setEnabled(false)
}

func elevateInstall(account string) error {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	return elevate([]string{"runner-install", user.User.Sid.String(), account})
}

func RequestRemoval() error {
	service, err := openService(windows.SERVICE_QUERY_STATUS)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return nil
	}
	if err != nil {
		return err
	}
	service.Close()
	if windows.GetCurrentProcessToken().IsElevated() {
		return Remove()
	}
	return elevate([]string{"runner-remove"})
}

func elevate(arguments []string) error {
	path, err := os.Executable()
	if err != nil {
		return err
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	ole := windows.NewLazySystemDLL("ole32.dll")
	hr, _, _ := ole.NewProc("CoInitializeEx").Call(0, 6)
	if int32(hr) < 0 {
		return errors.New("runner elevation initialization failed")
	}
	defer ole.NewProc("CoUninitialize").Call()
	verb, _ := windows.UTF16PtrFromString("runas")
	file, _ := windows.UTF16PtrFromString(path)
	args, _ := windows.UTF16PtrFromString(windows.ComposeCommandLine(arguments))
	var info struct {
		Size, Mask                        uint32
		Window                            uintptr
		Verb, File, Parameters, Directory *uint16
		Show                              int32
		Instance, List                    uintptr
		Class                             *uint16
		Key                               uintptr
		HotKey                            uint32
		Icon                              uintptr
		Process                           windows.Handle
	}
	info.Size = uint32(unsafe.Sizeof(info))
	info.Mask = 0x40 | 0x100 | 0x400
	info.Verb, info.File, info.Parameters = verb, file, args
	info.Show = 0
	ok, _, callErr := windows.NewLazySystemDLL("shell32.dll").NewProc("ShellExecuteExW").Call(uintptr(unsafe.Pointer(&info)))
	if ok == 0 {
		return callErr
	}
	defer windows.CloseHandle(info.Process)
	if _, err := windows.WaitForSingleObject(info.Process, windows.INFINITE); err != nil {
		return err
	}
	var exit uint32
	if err := windows.GetExitCodeProcess(info.Process, &exit); err != nil {
		return err
	}
	if exit != 0 {
		return fmt.Errorf("runner installation failed (exit %d)", exit)
	}
	return nil
}

// OwnsInstallation keeps disposable harness instances from controlling the
// real machine-wide runner's lifecycle.
func OwnsInstallation() bool {
	executable, err := os.Executable()
	if err != nil {
		return false
	}
	for _, hive := range []registry.Key{registry.CURRENT_USER, registry.LOCAL_MACHINE} {
		key, err := registry.OpenKey(hive, `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\Agent_b`, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		root, _, err := key.GetStringValue("InstallLocation")
		key.Close()
		if err == nil && root != "" && strings.EqualFold(filepath.Clean(filepath.Dir(executable)), filepath.Clean(root)) {
			return true
		}
	}
	return false
}
