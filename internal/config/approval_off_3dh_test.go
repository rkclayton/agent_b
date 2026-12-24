package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A saved "off" loads as boundary-only, keeps asking when a run repeats itself, and the
// person is told once.
func TestASavedApprovalOffBecomesBoundaryOnly3dh(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "harness.json")
	saved := Defaults(root)
	if err := saved.Save(path); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	old := strings.Replace(string(data), `"mode": "boundary-only"`, `"mode": "off"`, 1)
	if old == string(data) {
		t.Fatal("the fixture holds no approval mode")
	}
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, migrated, _, err := Load(path)
	if err != nil || !migrated || loaded.Approval.Mode != ApprovalModeBoundaryOnly || !loaded.Approval.AskOnRepeat || !slices.Contains(loaded.LoadNotices, ApprovalOffNotice) {
		t.Fatalf("approval=%+v migrated=%v notices=%q err=%v", loaded.Approval, migrated, loaded.LoadNotices, err)
	}
	again, _, _, err := Load(path)
	if err != nil || !again.Approval.AskOnRepeat || len(again.LoadNotices) != 0 {
		t.Fatalf("second load: approval=%+v notices=%q err=%v", again.Approval, again.LoadNotices, err)
	}
	again.Approval.Mode = "off"
	if again.Validate() == nil {
		t.Fatal("approval off can still be saved")
	}
}
