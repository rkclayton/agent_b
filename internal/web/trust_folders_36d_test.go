package web

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/session"
	"harness/internal/testdrive"
)

// absentShare is a share nobody has: resolving under it fails with the network's own error,
// as an entry on a disconnected drive or an offline share does.
const absentShare = `\\127.0.0.1\agentb-36d-absent\kept`

func trustServer(t *testing.T, saved ...config.TrustedFolder) (*Server, string) {
	t.Helper()
	root := t.TempDir()
	cfg := config.Defaults(root)
	cfg.Shell.TrustedFolders = saved
	path := filepath.Join(root, "harness.json")
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	return newTestServer(t, &cfg, path, root, RuntimeRoots{Application: root, Data: root, Profile: root, Workspace: root}, events.NewBus()), path
}

func trustedAfterRestart(t *testing.T, path string) []config.TrustedFolder {
	t.Helper()
	loaded, _, _, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return loaded.Shell.TrustedFolders
}

func holds(entries []config.TrustedFolder, path string) bool {
	for _, entry := range entries {
		if entry.Path == path {
			return true
		}
	}
	return false
}

// Item 36d check 1, in the test: his list held entries that no longer resolve, and the first
// of them failed every save at the resolve step; a drive root offered after it was never kept.
// Check 2 and 3 through the real save: a mapped drive's root, a folder under it, a local
// drive's root and a UNC path are each kept and still there after a restart.
func TestAlwaysKeepsADriveRootBehindAnEntryThatNoLongerResolves36d(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("drive letters are Windows")
	}
	if _, err := session.RealPath(absentShare); err == nil {
		t.Skip("the absent share resolved here")
	}
	folder := t.TempDir()
	if err := os.MkdirAll(filepath.Join(folder, "under"), 0o700); err != nil {
		t.Fatal(err)
	}
	network := testdrive.Network(t, testdrive.UnderShare(folder))
	local := testdrive.Subst(t, t.TempDir())
	unc := testdrive.UnderShare(t.TempDir())
	for _, offered := range []struct{ kind, path string }{{"mapped drive root", network}, {"folder under a mapped drive", network + "under"}, {"local drive root", local}, {"UNC path", unc}} {
		server, path := trustServer(t, config.TrustedFolder{Path: absentShare, Source: "card", AddedAt: "2026-12-01T00:00:00Z"})
		if err := server.TrustFolders([]string{offered.path}); err != nil {
			t.Fatalf("%s: %v", offered.kind, err)
		}
		real, err := session.RealPath(offered.path)
		if err != nil {
			t.Fatal(err)
		}
		kept := trustedAfterRestart(t, path)
		if !holds(kept, real) || !holds(kept, absentShare) || len(kept) != 2 {
			t.Fatalf("%s: after a restart the list is %+v, want %q kept beside the old entry", offered.kind, kept, real)
		}
	}
}

// Item 36d check 4: one entry whose drive has gone is left exactly as it is, a new folder is
// still kept, and when the drive is back the old entry resolves and covers its folder again.
func TestAnEntryOnADisconnectedDriveNeverBlocksANewOne36d(t *testing.T) {
	old, fresh := t.TempDir(), t.TempDir()
	written := old + string(filepath.Separator)
	// the drive is gone before the app starts, so its start-up pass meets it too
	gone := errors.New("the network path was not found")
	resolveTrustedFolder = func(path string) (string, error) {
		if strings.EqualFold(filepath.Clean(path), filepath.Clean(old)) {
			return "", &os.PathError{Op: "CreateFile", Path: path, Err: gone}
		}
		return session.RealPath(path)
	}
	t.Cleanup(func() { resolveTrustedFolder = session.RealPath })
	server, path := trustServer(t, config.TrustedFolder{Path: written, Source: "settings", AddedAt: "2026-12-01T00:00:00Z"})
	if err := server.TrustFolders([]string{fresh}); err != nil {
		t.Fatalf("a disconnected entry blocked a new one: %v", err)
	}
	kept := trustedAfterRestart(t, path)
	realFresh, _ := session.RealPath(fresh)
	if !holds(kept, written) || !holds(kept, realFresh) {
		t.Fatalf("kept %+v: want the old entry unchanged (%q) and the new one", kept, written)
	}
	// the drive is back
	resolveTrustedFolder = session.RealPath
	if err := server.TrustFolders([]string{t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(old, "report.txt")
	honoured := false
	for _, entry := range trustedAfterRestart(t, path) {
		honoured = honoured || session.PathWithin(entry.Path, inside)
	}
	if !honoured {
		t.Fatal("the old entry does not cover its folder once its drive is back")
	}
	// a new entry that itself cannot be resolved still fails, at the resolve step
	resolveTrustedFolder = func(string) (string, error) { return "", &os.PathError{Op: "CreateFile", Err: gone} }
	var failure *config.TrustFailure
	if err := server.TrustFolders([]string{filepath.Join(t.TempDir(), "new")}); !errors.As(err, &failure) || failure.Step != "resolve" {
		t.Fatalf("an unresolvable new entry: %v", err)
	}
}

// Item 36d check 5, the save step: a read-only settings file fails as read_only with its
// next step, and the list on disk is unchanged.
func TestAReadOnlySettingsFileSaysSo36d(t *testing.T) {
	server, path := trustServer(t)
	if err := os.Chmod(path, 0o400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o600) })
	err := server.TrustFolders([]string{t.TempDir()})
	var failure *config.TrustFailure
	if !errors.As(err, &failure) || failure.Step != "save" || failure.Class != "read_only" {
		t.Fatalf("err = %v (%+v)", err, failure)
	}
	if reason := failure.Reason(); !strings.HasPrefix(reason, "not kept as trusted (") || !strings.HasSuffix(reason, "clear the settings file's read-only flag, then choose Always again") {
		t.Fatalf("reason = %q", reason)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if kept := trustedAfterRestart(t, path); len(kept) != 0 {
		t.Fatalf("a failed save changed the list: %+v", kept)
	}
}

func TestTrustFailureClassesAreFixedWords36d(t *testing.T) {
	for _, want := range []struct {
		step string
		err  error
		path string
		kind string
	}{
		{"resolve", &os.PathError{Op: "CreateFile", Err: os.ErrNotExist}, "", "not_found"},
		{"resolve", &os.PathError{Op: "CreateFile", Err: os.ErrPermission}, "", "access_denied"},
		{"validate", errors.New("shell.trusted_folders[0].source: must be card or settings"), "", "invalid"},
		{"unavailable", nil, "", "unavailable"},
		{"save", errors.New("disk full"), "", "other"},
	} {
		if got := config.NewTrustFailure(want.step, want.err, want.path); got.Class != want.kind || got.Reason() == "" {
			t.Fatalf("%s %v: class %q reason %q", want.step, want.err, got.Class, got.Reason())
		}
	}
}

// A saved entry is not resolved again, at start or when a new folder is trusted: a share that
// takes seconds to refuse held the page back by its whole timeout (the release proof of
// v1.61.0 met 21 s). Only the new entry is resolved.
func TestASavedEntryIsNotResolvedAgainAtStartOrOnANewOne36d(t *testing.T) {
	saved, fresh := t.TempDir(), t.TempDir()
	var resolved []string
	resolveTrustedFolder = func(path string) (string, error) {
		resolved = append(resolved, path)
		return session.RealPath(path)
	}
	t.Cleanup(func() { resolveTrustedFolder = session.RealPath })
	server, path := trustServer(t, config.TrustedFolder{Path: saved, Source: "settings", AddedAt: "2026-12-01T00:00:00Z"})
	if len(resolved) != 0 {
		t.Fatalf("start resolved %d saved entries: %v", len(resolved), resolved)
	}
	if err := server.TrustFolders([]string{fresh}); err != nil {
		t.Fatal(err)
	}
	if len(resolved) != 1 || resolved[0] != fresh {
		t.Fatalf("trusting one new folder resolved %v; want only %q", resolved, fresh)
	}
	realFresh, _ := session.RealPath(fresh)
	if kept := trustedAfterRestart(t, path); !holds(kept, saved) || !holds(kept, realFresh) {
		t.Fatalf("kept %+v", kept)
	}
	// a new entry inside a saved one is still covered by it
	if err := server.TrustFolders([]string{filepath.Join(saved, ".")}); err != nil {
		t.Fatal(err)
	}
	if kept := trustedAfterRestart(t, path); len(kept) != 2 {
		t.Fatalf("a folder already covered was added again: %+v", kept)
	}
}
