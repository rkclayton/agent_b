//go:build windows

package runner

import (
	"bytes"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestFolderGrantPreservesExistingACL(t *testing.T) {
	dir := t.TempDir()
	sid, err := windows.StringToSid("S-1-5-80-10001-10002-10003-10004-10005")
	if err != nil {
		t.Fatal(err)
	}
	read := func() (*windows.SECURITY_DESCRIPTOR, *windows.ACL) {
		t.Helper()
		sd, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.OWNER_SECURITY_INFORMATION|windows.GROUP_SECURITY_INFORMATION)
		if err != nil {
			t.Fatal(err)
		}
		acl, _, err := sd.DACL()
		if err != nil {
			t.Fatal(err)
		}
		return sd, acl
	}
	before, beforeACL := read()
	added, err := grantFolder(dir, sid)
	if err != nil || !added {
		t.Fatalf("grant: %t %v", added, err)
	}
	_, acl := read()
	if _, ok := findGrant(acl, sid); !ok {
		t.Fatal("grant absent")
	}
	added, err = grantFolder(dir, sid)
	if err != nil || added {
		t.Fatalf("duplicate grant: %t %v", added, err)
	}
	if err := revokeFolder(dir, sid); err != nil {
		t.Fatal(err)
	}
	after, afterACL := read()
	if beforeACL.AceCount != afterACL.AceCount {
		t.Fatalf("ACL entries: %d / %d", beforeACL.AceCount, afterACL.AceCount)
	}
	for i := uint32(0); i < uint32(beforeACL.AceCount); i++ {
		var a, b *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(beforeACL, i, &a); err != nil {
			t.Fatal(err)
		}
		if err := windows.GetAce(afterACL, i, &b); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(unsafe.Slice((*byte)(unsafe.Pointer(a)), int(a.Header.AceSize)), unsafe.Slice((*byte)(unsafe.Pointer(b)), int(b.Header.AceSize))) {
			t.Fatalf("ACL entry %d changed", i)
		}
	}
	ownerBefore, _, err := before.Owner()
	if err != nil {
		t.Fatal(err)
	}
	ownerAfter, _, err := after.Owner()
	if err != nil {
		t.Fatal(err)
	}
	groupBefore, _, err := before.Group()
	if err != nil {
		t.Fatal(err)
	}
	groupAfter, _, err := after.Group()
	if err != nil {
		t.Fatal(err)
	}
	controlBefore, _, err := before.Control()
	if err != nil {
		t.Fatal(err)
	}
	controlAfter, _, err := after.Control()
	if err != nil {
		t.Fatal(err)
	}
	// Windows may mark the DACL auto-inherited after propagating a change.
	// Owner, group, protection status and every actual ACE must be identical.
	if !ownerBefore.Equals(ownerAfter) || !groupBefore.Equals(groupAfter) || controlBefore&windows.SE_DACL_PROTECTED != controlAfter&windows.SE_DACL_PROTECTED {
		t.Fatalf("folder security descriptor changed: %s / %s", before, after)
	}
}
