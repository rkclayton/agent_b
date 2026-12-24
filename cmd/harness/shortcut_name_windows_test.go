package main

import (
	"os"
	"path/filepath"
	"testing"
)

// A copy updated from an older release shows the present spelling in the Start menu.
func TestAnOverwrittenShortcutTakesTheNewSpelling(t *testing.T) {
	folder := t.TempDir()
	target, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Agent_b.lnk", "agent_b.lnk"} {
		if err := writeShellLink(shortcutSpec{Path: filepath.Join(folder, name), Target: target, WorkingDirectory: folder, Icon: target + ",0", Description: "Open agent_b"}); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := os.ReadDir(folder)
	if err != nil || len(entries) != 1 || entries[0].Name() != "agent_b.lnk" {
		t.Fatalf("shortcuts: %v %v", entries, err)
	}
}
