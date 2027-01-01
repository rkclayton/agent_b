//go:build windows

package web

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"harness/internal/hostplatform"
	"harness/internal/quietproc"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const signInSupported = true

func platformSignInCommand(application, config, data string) string {
	return fmt.Sprintf(`"%s" -installed-launch -at-logon -config "%s" -app-root "%s" -data-root "%s"`, filepath.Join(application, "Agent_b.exe"), config, application, data)
}

var folderPickerOwner atomic.Uintptr

func SetFolderPickerOwner(window uintptr) { folderPickerOwner.Store(window) }

const folderPickerScript = `
$ErrorActionPreference = 'Stop'
$phase = 3
try {
    Add-Type -AssemblyName System.Windows.Forms
    Add-Type -ReferencedAssemblies System.Windows.Forms -TypeDefinition @'
using System;
using System.Runtime.InteropServices;
using System.Windows.Forms;
public sealed class AgentBFolderOwner : IWin32Window {
    [DllImport("user32.dll")] private static extern bool IsWindow(IntPtr window);
    public AgentBFolderOwner(IntPtr window) { Handle = window; }
    public IntPtr Handle { get; private set; }
    public bool Exists { get { return IsWindow(Handle); } }
}
'@
    $phase = 4
    $owner = [AgentBFolderOwner]::new([IntPtr]::new([long]$env:AGENTB_PICKER_WINDOW))
    if (!$owner.Exists) { exit $phase }
    $phase = 5
    $dialog = New-Object System.Windows.Forms.FolderBrowserDialog
    try {
        $dialog.Description = 'Choose a folder'
        $dialog.SelectedPath = $env:AGENTB_PICKER_INITIAL
        switch ($dialog.ShowDialog($owner)) {
            'Cancel' { exit 2 }
            'OK' {
                if (!$dialog.SelectedPath) { exit 6 }
                [Console]::OutputEncoding = [Text.UTF8Encoding]::new($false)
                [Console]::Out.Write($dialog.SelectedPath)
                exit 0
            }
            default { exit 6 }
        }
    } finally { $dialog.Dispose() }
} catch {
    [Console]::Out.Write(('{0:X8}' -f $_.Exception.GetBaseException().HResult))
    exit $phase
}`

func encodedFolderPickerScript() string {
	units := utf16.Encode([]rune(folderPickerScript))
	wire := make([]byte, len(units)*2)
	for i, unit := range units {
		wire[i*2] = byte(unit)
		wire[i*2+1] = byte(unit >> 8)
	}
	return base64.StdEncoding.EncodeToString(wire)
}

func nativeFolderPicker(ctx context.Context, initial string) (string, error) {
	owner := folderPickerOwner.Load()
	if owner == 0 {
		return "", errors.New("Open the Agent_b window to choose a folder")
	}
	cmd := quietproc.Quiet(exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-STA", "-EncodedCommand", encodedFolderPickerScript()))
	cmd.Env = append(cmd.Environ(), "AGENTB_PICKER_WINDOW="+strconv.FormatUint(uint64(owner), 10), "AGENTB_PICKER_INITIAL="+initial)
	var output bytes.Buffer
	cmd.Stdout = &output
	tree, err := hostplatform.StartOwnedCommand(cmd)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
			return "", errors.New("Windows PowerShell was not found")
		}
		var code syscall.Errno
		if errors.As(err, &code) {
			return "", fmt.Errorf("Windows PowerShell could not start the folder dialog (Windows error %d)", code)
		}
		return "", errors.New("Windows PowerShell could not start the folder dialog")
	}
	defer tree.Stop()
	err = cmd.Wait()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	return folderPickerResult(output.String(), err)
}

func folderPickerResult(output string, err error) (string, error) {
	if err == nil && strings.TrimSpace(output) != "" {
		return output, nil
	}
	if err == nil {
		return "", errors.New("Windows returned no selected folder")
	}
	var processExit *exec.ExitError
	if !errors.As(err, &processExit) {
		return "", errors.New("The folder dialog process did not complete")
	}
	switch processExit.ExitCode() {
	case 2:
		return "", nil
	case 3:
		return "", folderPickerError("Windows could not load the folder dialog", output)
	case 4:
		return "", errors.New("The Agent_b window closed before the folder dialog opened")
	case 5:
		return "", folderPickerError("Windows could not open the folder dialog", output)
	case 6:
		return "", errors.New("Windows returned no selected folder")
	default:
		return "", fmt.Errorf("The folder dialog process exited with code %d", processExit.ExitCode())
	}
}

func folderPickerError(reason, code string) error {
	if _, err := strconv.ParseUint(code, 16, 32); len(code) == 8 && err == nil {
		return fmt.Errorf("%s (0x%s)", reason, code)
	}
	return errors.New(reason)
}

// signInStartEnabled reads what Windows' Startup page shows: on when the Run value
// exists and its StartupApproved state is absent or has bit 0 clear (02 on, 03 off).
func signInStartEnabled() (bool, error) {
	run, err := registry.OpenKey(registry.CURRENT_USER, signInRunKey, registry.QUERY_VALUE)
	if err == registry.ErrNotExist {
		return false, nil
	} else if err != nil {
		return false, err
	}
	defer run.Close()
	if _, _, err := run.GetStringValue(signInValue); err == registry.ErrNotExist {
		return false, nil
	} else if err != nil {
		return false, err
	}
	approved, err := registry.OpenKey(registry.CURRENT_USER, signInApprovedKey, registry.QUERY_VALUE)
	if err != nil {
		return true, nil
	}
	defer approved.Close()
	state, _, err := approved.GetBinaryValue(signInValue)
	return err != nil || len(state) == 0 || state[0]&1 == 0, nil
}

func setSignInStart(enabled bool, command string) error {
	if !enabled {
		for _, path := range []string{signInRunKey, signInApprovedKey} {
			if key, err := registry.OpenKey(registry.CURRENT_USER, path, registry.SET_VALUE); err == nil {
				err = key.DeleteValue(signInValue)
				key.Close()
				if err != nil && err != registry.ErrNotExist {
					return err
				}
			}
		}
		return nil
	}
	run, _, err := registry.CreateKey(registry.CURRENT_USER, signInRunKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer run.Close()
	if err := run.SetStringValue(signInValue, command); err != nil {
		return err
	}
	// Turning it on here also turns it on in Windows' page, whatever that page said.
	approved, _, err := registry.CreateKey(registry.CURRENT_USER, signInApprovedKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer approved.Close()
	return approved.SetBinaryValue(signInValue, []byte{2, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0})
}

// osVersion is the OS version: numbers only.
func osVersion() string {
	info := windows.RtlGetVersion()
	return fmt.Sprintf("windows %d.%d.%d", info.MajorVersion, info.MinorVersion, info.BuildNumber)
}

// totalRAM is the installed memory, from GlobalMemoryStatusEx.
func totalRAM() int64     { total, _ := physicalMemory(); return total }
func speechMemory() int64 { _, free := physicalMemory(); return free }
func physicalMemory() (int64, int64) {
	var status struct {
		Length, MemoryLoad                                 uint32
		TotalPhys, AvailPhys, TotalPageFile, AvailPageFile uint64
		TotalVirtual, AvailVirtual, AvailExtendedVirtual   uint64
	}
	status.Length = uint32(unsafe.Sizeof(status))
	proc := windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalMemoryStatusEx")
	if ok, _, _ := proc.Call(uintptr(unsafe.Pointer(&status))); ok == 0 {
		return 0, 0
	}
	return int64(status.TotalPhys), int64(status.AvailPhys)
}
