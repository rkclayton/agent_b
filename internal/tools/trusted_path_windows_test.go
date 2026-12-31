package tools

import (
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/session"
)

func TestTrustedLocalPathSkipsUnreachableShare(t *testing.T) {
	local := t.TempDir()
	target := filepath.Join(local, "fixture.txt")
	share := `\\fixture.invalid\offline`
	calls := 0
	resolve := func(path string) (string, error) {
		if path == share {
			calls++
			time.Sleep(150 * time.Millisecond)
			return "", fs.ErrNotExist
		}
		return session.RealPath(path)
	}
	start := time.Now()
	if !trustedPathUsing(target, []config.TrustedFolder{{Path: share}, {Path: local}}, resolve) {
		t.Fatal("local target lost trust")
	}
	if elapsed := time.Since(start); calls != 0 || elapsed >= 100*time.Millisecond {
		t.Fatalf("local check queried %d shares and took %s", calls, elapsed)
	}
	if trustedPathUsing(target, []config.TrustedFolder{{Path: share}}, resolve) || calls != 0 {
		t.Fatal("an untrusted local target consulted the share or was allowed")
	}
	canonical, err := session.RealPath(local)
	if err != nil {
		t.Fatal(err)
	}
	if root := trustedRootUsing(target, []config.TrustedFolder{{Path: share}, {Path: filepath.Dir(local)}, {Path: local}}, resolve, true); root != canonical || calls != 0 {
		t.Fatalf("code project root = %q, queried %d shares", root, calls)
	}
}

func TestTrustedNetworkDriveAndLinkTargets(t *testing.T) {
	share := `\\fixture.invalid\work`
	roots := []config.TrustedFolder{{Path: share}}
	for _, test := range []struct {
		request, actual string
		trusted         bool
	}{
		{`Z:\notes.txt`, share + `\notes.txt`, true},
		{`Z:\jump\notes.txt`, share + `-other\notes.txt`, false},
		{`C:\jump\notes.txt`, share + `\notes.txt`, true},
		{`C:\jump\notes.txt`, `C:\untrusted\notes.txt`, false},
	} {
		resolve := func(path string) (string, error) {
			switch path {
			case share:
				return share, nil
			case test.request:
				return test.actual, nil
			default:
				t.Fatalf("unexpected resolution of %q", path)
				return "", fs.ErrInvalid
			}
		}
		if got := trustedPathUsing(test.request, roots, resolve); got != test.trusted {
			t.Errorf("%s resolved to %s: trusted = %v", test.request, test.actual, got)
		}
	}
}
