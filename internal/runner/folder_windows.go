//go:build windows

package runner

import (
	"errors"
	"fmt"
	"log"
	"path/filepath"

	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The service SID is stable across installations and is also present when the
// service uses a group managed service account.
func serviceSID() (*windows.SID, error) {
	sid, _, _, err := windows.LookupSID("", `NT SERVICE\`+ServiceName)
	return sid, err
}

const accessMask = windows.FILE_GENERIC_READ | windows.FILE_GENERIC_WRITE | windows.FILE_GENERIC_EXECUTE | windows.DELETE
const inheritance = windows.OBJECT_INHERIT_ACE | windows.CONTAINER_INHERIT_ACE

type folderGrant struct {
	path   string
	refs   int
	added  bool
	forget func()
}

var grants = struct {
	sync.Mutex
	folders map[string]*folderGrant
}{folders: make(map[string]*folderGrant)}

func findGrant(acl *windows.ACL, sid *windows.SID) (uint32, bool) {
	if acl == nil {
		return 0, false
	}
	for index := uint32(0); index < uint32(acl.AceCount); index++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if windows.GetAce(acl, index, &ace) != nil {
			continue
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || ace.Header.AceFlags != inheritance || ace.Mask != accessMask {
			continue
		}
		aceSID := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if sid.Equals(aceSID) {
			return index, true
		}
	}
	return 0, false
}

func grantFolder(path string, sid *windows.SID) (bool, error) {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return false, err
	}
	acl, _, err := sd.DACL()
	if err != nil {
		return false, err
	}
	if acl == nil {
		return false, nil
	}
	if _, ok := findGrant(acl, sid); ok {
		return false, nil
	}
	updated, err := addGrant(acl, sid)
	if err != nil {
		return false, err
	}
	if err = windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION, nil, nil, updated, nil); err != nil {
		return false, err
	}
	return true, nil
}

var (
	advapi        = windows.NewLazySystemDLL("advapi32.dll")
	initACL       = advapi.NewProc("InitializeAcl")
	addACE        = advapi.NewProc("AddAce")
	addAllowedACE = advapi.NewProc("AddAccessAllowedAceEx")
)

func addGrant(acl *windows.ACL, sid *windows.SID) (*windows.ACL, error) {
	size := int(unsafe.Sizeof(windows.ACL{})) + 8 + sid.Len()
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(acl, i, &ace); err != nil {
			return nil, err
		}
		size += int(ace.Header.AceSize)
	}
	if size > 65535 {
		return nil, fmt.Errorf("folder ACL is too large")
	}
	buffer := make([]byte, size)
	updated := (*windows.ACL)(unsafe.Pointer(&buffer[0]))
	const revision = 4
	if result, _, err := initACL.Call(uintptr(unsafe.Pointer(updated)), uintptr(size), revision); result == 0 {
		return nil, err
	}
	added := false
	appendGrant := func() error {
		result, _, err := addAllowedACE.Call(uintptr(unsafe.Pointer(updated)), revision, inheritance, accessMask, uintptr(unsafe.Pointer(sid)))
		if result == 0 {
			return err
		}
		added = true
		return nil
	}
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(acl, i, &ace); err != nil {
			return nil, err
		}
		if !added && ace.Header.AceFlags&windows.INHERITED_ACE != 0 {
			if err := appendGrant(); err != nil {
				return nil, err
			}
		}
		if result, _, err := addACE.Call(uintptr(unsafe.Pointer(updated)), revision, 0xffffffff, uintptr(unsafe.Pointer(ace)), uintptr(ace.Header.AceSize)); result == 0 {
			return nil, err
		}
	}
	if !added {
		if err := appendGrant(); err != nil {
			return nil, err
		}
	}
	return updated, nil
}

var deleteACE = windows.NewLazySystemDLL("advapi32.dll").NewProc("DeleteAce")

func revokeFolder(path string, sid *windows.SID) error {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	acl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	index, found := findGrant(acl, sid)
	if !found {
		return nil
	}
	result, _, callErr := deleteACE.Call(uintptr(unsafe.Pointer(acl)), uintptr(index))
	if result == 0 {
		return callErr
	}
	return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION, nil, nil, acl, nil)
}

// Grant holds a reference to the chat's folder ACL for the lifetime of its
// execution. Concurrent commands using the same folder release it only when
// the last command exits.
func Grant(path string) (func() error, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, err
	}
	resolved, err = filepath.Abs(resolved)
	if err != nil {
		return nil, err
	}
	key := strings.ToLower(resolved)
	sid, err := serviceSID()
	if err != nil {
		return nil, err
	}
	grants.Lock()
	defer grants.Unlock()
	item := grants.folders[key]
	if item == nil {
		forget := recordLease("folder", resolved)
		added, err := grantFolder(resolved, sid)
		if err != nil || !added {
			forget()
		}
		if err != nil {
			return nil, fmt.Errorf("grant runner folder: %w", err)
		}
		item = &folderGrant{path: resolved, added: added, forget: forget}
		grants.folders[key] = item
	}
	item.refs++
	releaseGit, gitErr := safeDirectory(resolved)
	if gitErr != nil {
		log.Printf("runner Git safe directory failed: %T", gitErr)
	}
	var once sync.Once
	var revokeErr error
	return func() error {
		once.Do(func() {
			grants.Lock()
			defer grants.Unlock()
			item.refs--
			if item.refs == 0 {
				if item.added {
					revokeErr = revokeFolder(item.path, sid)
				}
				if revokeErr == nil {
					item.forget()
					delete(grants.folders, key)
				}
			}
		})
		if releaseGit != nil {
			return errors.Join(revokeErr, releaseGit())
		}
		return revokeErr
	}, nil
}
