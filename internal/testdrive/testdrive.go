// Package testdrive makes drive letters for tests and removes them when the test ends: a
// local drive substituted for a folder, and a network drive mapped to a share (item 36d).
// It is used only by tests.
package testdrive

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"

	"harness/internal/quietproc"
)

// LoopbackShare is the machine's own C: as a network share, reachable without a server.
const LoopbackShare = `\\127.0.0.1\C$`

func free(t testing.TB) string {
	t.Helper()
	for letter := 'P'; letter <= 'Y'; letter++ {
		if _, err := os.Lstat(string(letter) + `:\`); os.IsNotExist(err) {
			return string(letter) + ":"
		}
	}
	t.Skip("no free drive letter from P to Y")
	return ""
}

func run(t testing.TB, name string, args ...string) error {
	t.Helper()
	out, err := quietproc.Quiet(exec.Command(name, args...)).CombinedOutput()
	if err != nil {
		t.Logf("%s %s: %v %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return err
}

// Subst gives dir a drive letter of its own and returns its root, such as `P:\`.
func Subst(t testing.TB, dir string) string {
	t.Helper()
	if runtime.GOOS != "windows" {
		t.Skip("drive letters are Windows")
	}
	letter := free(t)
	if run(t, "subst", letter, dir) != nil {
		t.Skip("subst is not available here")
	}
	t.Cleanup(func() { _ = run(t, "subst", letter, "/d") })
	return letter + `\`
}

// Network maps share to a drive letter for this logon and returns its root.
func Network(t testing.TB, share string) string {
	t.Helper()
	if runtime.GOOS != "windows" {
		t.Skip("drive letters are Windows")
	}
	if _, err := os.Stat(share + `\`); err != nil {
		t.Skipf("the loopback share is not reachable here: %v", err)
	}
	letter := free(t)
	if run(t, "net", "use", letter, share, "/persistent:no") != nil {
		t.Skip("net use is not available here")
	}
	t.Cleanup(func() { _ = run(t, "net", "use", letter, "/delete", "/y") })
	return letter + `\`
}

// UnderShare is path (on C:) as seen through LoopbackShare.
func UnderShare(path string) string {
	return LoopbackShare + strings.TrimPrefix(strings.TrimPrefix(path, "C:"), "c:")
}
