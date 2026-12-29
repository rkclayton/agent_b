package runner

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"harness/internal/quietproc"
)

var (
	ipHelper          = windows.NewLazySystemDLL("iphlpapi.dll")
	notifyLANAddress  = ipHelper.NewProc("NotifyUnicastIpAddressChange")
	cancelLANAddress  = ipHelper.NewProc("CancelMibChangeNotify2")
	bestLANInterface  = ipHelper.NewProc("GetBestInterface")
	lanWatchID        atomic.Uintptr
	lanWatches        sync.Map
	lanAddressChanged = syscall.NewCallback(func(id, _row, _kind uintptr) uintptr {
		if value, ok := lanWatches.Load(id); ok {
			select {
			case value.(chan struct{}) <- struct{}{}:
			default:
			}
		}
		return 0
	})
)

// LANAddressChanges signals Windows IPv4 address changes until the pairing ends.
// The address itself stays in the OS callback. A burst needs only one refresh.
func LANAddressChanges(ctx context.Context) (<-chan struct{}, error) {
	id := lanWatchID.Add(1)
	changed := make(chan struct{}, 1)
	lanWatches.Store(id, changed)
	var handle windows.Handle
	result, _, _ := notifyLANAddress.Call(windows.AF_INET, lanAddressChanged, id, 1, uintptr(unsafe.Pointer(&handle)))
	if result != 0 {
		lanWatches.Delete(id)
		return nil, syscall.Errno(result)
	}
	context.AfterFunc(ctx, func() {
		lanWatches.Delete(id)
		cancelLANAddress.Call(uintptr(handle))
	})
	return changed, nil
}

// LANNetworkProfile reads the profile of the IPv4 interface used for the
// preferred LAN address. The destination is only a route lookup, never a packet.
func LANNetworkProfile(ctx context.Context) (string, error) {
	const testDestination = 0x010200c0 // IPv4 192.0.2.1 in network byte order
	var index uint32
	result, _, _ := bestLANInterface.Call(testDestination, uintptr(unsafe.Pointer(&index)))
	selector := "-IPv4Connectivity Subnet,LocalNetwork,Internet"
	if result == 0 && index != 0 {
		selector = "-InterfaceIndex " + strconv.FormatUint(uint64(index), 10)
	}
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return "", err
	}
	ctx, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	command := exec.CommandContext(ctx, filepath.Join(system, "WindowsPowerShell", "v1.0", "powershell.exe"),
		"-NoLogo", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command",
		"Get-NetConnectionProfile "+selector+" -ErrorAction Stop | ForEach-Object { $_.NetworkCategory.ToString() }")
	quietproc.Quiet(command)
	raw, err := command.Output()
	if err != nil {
		return "", fmt.Errorf("read Windows network profile: %w", err)
	}
	category := strings.TrimSpace(string(raw))
	switch category {
	case "Public", "Private", "DomainAuthenticated":
		return category, nil
	default:
		return "", fmt.Errorf("Windows network profile was unavailable")
	}
}
