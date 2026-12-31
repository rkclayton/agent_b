package runner

import (
	"context"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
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

// LANNetworkProfile asks Network List Manager about the adapter used by the
// preferred IPv4 route. GetBestInterface only looks up the route.
func LANNetworkProfile(ctx context.Context) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	var index uint32
	if rc, _, _ := bestLANInterface.Call(0x010200c0, uintptr(unsafe.Pointer(&index))); rc != 0 {
		return "", syscall.Errno(rc)
	}
	var luid uint64
	var adapter windows.GUID
	if rc, _, _ := lanIndexToLuid.Call(uintptr(index), uintptr(unsafe.Pointer(&luid))); rc != 0 {
		return "", syscall.Errno(rc)
	}
	if rc, _, _ := lanLuidToGUID.Call(uintptr(unsafe.Pointer(&luid)), uintptr(unsafe.Pointer(&adapter))); rc != 0 {
		return "", syscall.Errno(rc)
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	hr, _, _ := lanCOMInit.Call(0, 0)
	if int32(hr) < 0 {
		return "", fmt.Errorf("initialize network list: HRESULT %#x", uint32(hr))
	}
	defer windows.CoUninitialize()
	class, err := windows.GUIDFromString("{DCB00C01-570F-4A9B-8D69-199FDBA5723B}")
	if err != nil {
		return "", err
	}
	iid, err := windows.GUIDFromString("{DCB00000-570F-4A9B-8D69-199FDBA5723B}")
	if err != nil {
		return "", err
	}
	var manager, enum *lanCOM
	hr, _, _ = lanCOMCreate.Call(uintptr(unsafe.Pointer(&class)), 0, 0x17, uintptr(unsafe.Pointer(&iid)), uintptr(unsafe.Pointer(&manager)))
	if int32(hr) < 0 {
		return "", fmt.Errorf("open network list: HRESULT %#x", uint32(hr))
	}
	defer manager.release()
	if err := manager.get(9, unsafe.Pointer(&enum)); err != nil {
		return "", err
	}
	defer enum.release()
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		var connection *lanCOM
		var fetched uint32
		hr, _, _ = syscall.SyscallN(enum.table[8], uintptr(unsafe.Pointer(enum)), 1, uintptr(unsafe.Pointer(&connection)), uintptr(unsafe.Pointer(&fetched)))
		if int32(hr) < 0 {
			return "", fmt.Errorf("enumerate networks: HRESULT %#x", uint32(hr))
		}
		if fetched == 0 {
			return "", fmt.Errorf("preferred network unavailable")
		}
		category, err := connection.category(adapter)
		connection.release()
		if err != nil || category != "" {
			return category, err
		}
	}
}

var (
	lanIndexToLuid = ipHelper.NewProc("ConvertInterfaceIndexToLuid")
	lanLuidToGUID  = ipHelper.NewProc("ConvertInterfaceLuidToGuid")
	lanOLE         = windows.NewLazySystemDLL("ole32.dll")
	lanCOMInit     = lanOLE.NewProc("CoInitializeEx")
	lanCOMCreate   = lanOLE.NewProc("CoCreateInstance")
)

// netlistmgr.h declares dual interfaces. The seven IUnknown and IDispatch
// methods precede the network methods in each vtable.
type lanCOM struct{ table *[19]uintptr }

func (p *lanCOM) release() { syscall.SyscallN(p.table[2], uintptr(unsafe.Pointer(p))) }
func (p *lanCOM) get(slot int, out unsafe.Pointer) error {
	hr, _, _ := syscall.SyscallN(p.table[slot], uintptr(unsafe.Pointer(p)), uintptr(out))
	if int32(hr) < 0 {
		return fmt.Errorf("network property %d: HRESULT %#x", slot, uint32(hr))
	}
	return nil
}
func (p *lanCOM) category(adapter windows.GUID) (string, error) {
	var id windows.GUID
	if err := p.get(12, unsafe.Pointer(&id)); err != nil {
		return "", err
	} // GetAdapterId
	if id != adapter {
		return "", nil
	}
	var network *lanCOM
	if err := p.get(7, unsafe.Pointer(&network)); err != nil {
		return "", err
	} // GetNetwork
	defer network.release()
	var category uint32
	if err := network.get(18, unsafe.Pointer(&category)); err != nil {
		return "", err
	} // GetCategory
	switch category {
	case 0:
		return "Public", nil
	case 1:
		return "Private", nil
	case 2:
		return "DomainAuthenticated", nil
	}
	return "", fmt.Errorf("unrecognized network category")
}
