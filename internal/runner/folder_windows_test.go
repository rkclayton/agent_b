//go:build windows

package runner

import (
	"testing"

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
		sd, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
		if err != nil {
			t.Fatal(err)
		}
		acl, _, err := sd.DACL()
		if err != nil {
			t.Fatal(err)
		}
		return sd, acl
	}
	before, _ := read()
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
	after, _ := read()
	if before.String() != after.String() {
		t.Fatalf("ACL changed: %s / %s", before, after)
	}
}
