package updater

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestKeepRunningSetupAndNearestRollback761(t *testing.T) {
	data := t.TempDir()
	dir := filepath.Join(data, "updates")
	makeSetup := func(version string) string {
		base := filepath.Join(dir, version)
		if err := os.MkdirAll(base, 0700); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(base, setupName)
		for _, file := range []string{p, p + ".part"} {
			if err := os.WriteFile(file, []byte("fixture"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		return p
	}
	var paths []string
	for i := 0; i < 20; i++ {
		paths = append(paths, makeSetup(fmt.Sprintf("v1.%d.0", i)))
	}
	other := makeSetup("v01.4.0")
	external := makeSetup("manual")
	if err := os.Symlink(filepath.Dir(external), filepath.Join(dir, "v0.1.0")); err != nil {
		t.Log(err)
	}
	PruneSetups(data, "v1.18.0")
	for i, p := range paths {
		_, err := os.Stat(p)
		if i < 17 && !errors.Is(err, os.ErrNotExist) || i >= 17 && err != nil {
			t.Error(i, err)
		}
		if _, err := os.Stat(p + ".part"); err != nil {
			t.Error(err)
		}
	}
	for _, p := range []string{other, external} {
		if _, err := os.Stat(p); err != nil {
			t.Error(err)
		}
	}
}
func TestStallReasonsSurviveReplay761(t *testing.T) {
	for _, reason := range []string{"auto_update_off", "user_postponed", "run_in_progress", "download_failed"} {
		data := t.TempDir()
		RecordStall(data, "v1.0.0", "v1.0.1", reason)
		if !ReplayAttempts(data, func(kind, at string, row map[string]any, ack func()) bool {
			if kind != "update.stall" || row["reason"] != reason {
				t.Fatal(kind, row)
			}
			ack()
			return true
		}) {
			t.Fatal(reason)
		}
	}
}
