//go:build windows

package runner

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/eventlog"
	"golang.org/x/sys/windows/svc/mgr"
	"harness/internal/updater"
)

func installRoot() (string, error) {
	root, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if err != nil {
		return "", err
	}
	return filepath.Join(root, ServiceName), nil
}

func secureDirectory(path, descriptor string) error {
	if err := os.Mkdir(path, 0700); err != nil && !os.IsExist(err) {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("runner directory is not a regular directory")
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || !strings.EqualFold(resolved, path) {
		return errors.New("runner directory resolves outside its expected location")
	}
	sd, err := windows.SecurityDescriptorFromString(descriptor)
	if err != nil {
		return err
	}
	acl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil)
}

func copyRunner(source, destination string) error {
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer input.Close()
	file, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(file, input)
	closeErr := file.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}

func installServiceAccess(service *mgr.Service, owner string) error {
	descriptor, err := windows.SecurityDescriptorFromString("D:P(A;;GA;;;SY)(A;;GA;;;BA)(A;;LCRPWPLO;;;" + owner + ")")
	if err != nil {
		return err
	}
	acl, _, err := descriptor.DACL()
	if err != nil {
		return err
	}
	return windows.SetSecurityInfo(service.Handle, windows.SE_SERVICE, windows.DACL_SECURITY_INFORMATION, nil, nil, acl, nil)
}

func waitService(service *mgr.Service, want svc.State) error {
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		status, err := service.Query()
		if err != nil {
			return err
		}
		if status.State == want {
			return nil
		}
		if want == svc.Running && status.State == svc.Stopped {
			return fmt.Errorf("runner stopped during startup (exit %d)", status.Win32ExitCode)
		}
		time.Sleep(100 * time.Millisecond)
	}
	return errors.New("runner service transition timed out")
}

// Install is called only in the elevated installation entry point after the
// user's Settings save. The executable is kept below Program Files, never in
// the chat folder or an operator-writable profile.
func Install(owner, account string) error {
	if !windows.GetCurrentProcessToken().IsElevated() {
		return errors.New("runner installation requires elevation")
	}
	sid, err := windows.StringToSid(owner)
	if err != nil {
		return err
	}
	owner = sid.String()
	if account == "" {
		account = `NT SERVICE\` + ServiceName
	}
	if !strings.EqualFold(account, `NT SERVICE\`+ServiceName) && !strings.HasSuffix(account, "$") {
		return errors.New("runner account must be a group managed service account")
	}
	manager, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer manager.Disconnect()
	if existing, err := manager.OpenService(ServiceName); err == nil {
		existing.Close()
		return errors.New("runner service already installed")
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	signature, err := updater.InspectSignature(executable)
	if err != nil || signature.Status != "Valid" {
		return errors.New("runner executable signature could not be verified")
	}
	root, err := installRoot()
	if err != nil {
		return err
	}
	if err := secureDirectory(root, "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FRFX;;;BU)"); err != nil {
		return err
	}
	binary := filepath.Join(root, "AgentB.Runner.exe")
	if err := copyRunner(executable, binary); err != nil {
		return err
	}
	installed := false
	defer func() {
		if !installed {
			_ = os.Remove(binary)
		}
	}()
	home := filepath.Join(root, "Home")
	service, err := manager.CreateService(ServiceName, binary, mgr.Config{
		DisplayName: "AgentB Runner", Description: "Runs contained chat tools under a Windows service identity.", StartType: mgr.StartManual,
		ServiceStartName: account, SidType: windows.SERVICE_SID_TYPE_UNRESTRICTED,
	}, "runner-service", owner, home)
	if err != nil {
		return err
	}
	defer service.Close()
	defer func() {
		if !installed {
			_ = service.Delete()
		}
	}()
	serviceUser, err := serviceSID()
	if err != nil {
		return err
	}
	if err := secureDirectory(root, "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FRFX;;;BU)(A;OICI;FRFX;;;"+serviceUser.String()+")"); err != nil {
		return err
	}
	if err := secureDirectory(home, "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;0x1301bf;;;"+serviceUser.String()+")"); err != nil {
		return err
	}
	if err := installServiceAccess(service, owner); err != nil {
		return err
	}
	// Retain only the privilege required for folder traversal. Identification-
	// level pipe authentication does not request impersonation privilege.
	// Construct the required double-NUL terminated multi-string.
	privileges, _ := windows.UTF16FromString("SeChangeNotifyPrivilege")
	privileges = append(privileges, 0)
	info := struct{ Names *uint16 }{&privileges[0]}
	if err := windows.ChangeServiceConfig2(service.Handle, windows.SERVICE_CONFIG_REQUIRED_PRIVILEGES_INFO, (*byte)(unsafe.Pointer(&info))); err != nil {
		return err
	}
	if err := eventlog.InstallAsEventCreate(ServiceName, eventlog.Info|eventlog.Warning|eventlog.Error); err != nil {
		return err
	}
	defer func() {
		if !installed {
			_ = eventlog.Remove(ServiceName)
		}
	}()
	if err := service.Start(); err != nil {
		return err
	}
	if err := waitService(service, svc.Running); err != nil {
		return err
	}
	installed = true
	return nil
}

// Remove unregisters the dedicated service and its installed files. The data
// root and chat folders are never touched.
func Remove() error {
	if !windows.GetCurrentProcessToken().IsElevated() {
		return errors.New("runner removal requires elevation")
	}
	manager, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer manager.Disconnect()
	service, err := manager.OpenService(ServiceName)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return nil
	}
	if err != nil {
		return err
	}
	defer service.Close()
	root, err := installRoot()
	if err != nil {
		return err
	}
	cfg, err := service.Config()
	if err != nil {
		return err
	}
	expected := filepath.Join(root, "AgentB.Runner.exe")
	if !strings.HasPrefix(strings.ToLower(cfg.BinaryPathName), strings.ToLower(windows.EscapeArg(expected)+" ")) {
		return errors.New("runner registration does not match its installed executable")
	}
	status, err := service.Query()
	if err != nil {
		return err
	}
	if status.State != svc.Stopped {
		if status.State != svc.StopPending {
			if _, err := service.Control(svc.Stop); err != nil {
				return err
			}
		}
		if err := waitService(service, svc.Stopped); err != nil {
			return err
		}
	}
	if err := service.Delete(); err != nil {
		return err
	}
	_ = eventlog.Remove(ServiceName)
	if err := os.Remove(expected); err != nil && !os.IsNotExist(err) {
		return err
	}
	// Home is exclusively the service's scratch/cache directory.
	home := filepath.Join(root, "Home")
	resolved, err := filepath.EvalSymlinks(home)
	if err == nil && strings.EqualFold(home, resolved) {
		if err := os.RemoveAll(home); err != nil {
			return err
		}
	}
	_ = os.Remove(root)
	return nil
}

func Update(owner, account string) error {
	if !windows.GetCurrentProcessToken().IsElevated() {
		return errors.New("runner update requires elevation")
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	signature, err := updater.InspectSignature(executable)
	if err != nil || signature.Status != "Valid" {
		return errors.New("runner executable signature could not be verified")
	}
	if err := Remove(); err != nil {
		return err
	}
	return Install(owner, account)
}
