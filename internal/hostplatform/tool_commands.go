package hostplatform

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
)

func Identity() (string, string) { return runtime.GOOS, runtime.GOARCH }
func ConnectionRefused(err error) bool {
	return errors.Is(err, syscall.ECONNREFUSED) || Desktop && errors.Is(err, syscall.Errno(10061))
}
func IgnoreCase(value string) string {
	if Desktop {
		return strings.ToLower(value)
	}
	return value
}
func ExitCode(exit int) (int64, *uint32) {
	if Desktop {
		native := uint32(exit)
		return int64(int32(native)), &native
	}
	return int64(exit), nil
}
func AmbiguousDrivePath(value string) bool {
	return Desktop && !filepath.IsAbs(value) && (filepath.VolumeName(value) != "" || strings.HasPrefix(value, "\\") || strings.HasPrefix(value, "/") && strings.ContainsAny(value[1:], "/\\"))
}
func RootRelativePath(value string) bool {
	return Desktop && strings.HasPrefix(value, "/") && !filepath.IsAbs(value)
}
func SlashSwitch(value string) bool {
	return Desktop && strings.HasPrefix(value, "/") && !strings.ContainsAny(value[1:], "/\\")
}
func ArgumentIsDevice(value string, isDevice func(string) bool) bool {
	return Desktop && isDevice(filepath.FromSlash(value))
}
func ExecutableCandidate(file string) string {
	if Desktop && filepath.Ext(file) == "" {
		return file + ".exe"
	}
	return file
}
func ExecutableExtension(file string) bool {
	if !Desktop {
		return true
	}
	ext := strings.ToLower(filepath.Ext(file))
	return ext == ".exe" || ext == ".com"
}
func ExecutableMode(mode os.FileMode) bool {
	return mode.IsRegular() && (Desktop || mode.Perm()&0111 != 0)
}
func EnvironmentName(value string) string {
	if Desktop {
		return strings.ToUpper(value)
	}
	return value
}
func SameEnvironmentName(left, right string) bool {
	if Desktop {
		return strings.EqualFold(left, right)
	}
	return left == right
}
func NPMCommand(node string, args []string) (string, []string, error) {
	if !Desktop {
		npm, err := exec.LookPath("npm")
		if err != nil {
			return "", nil, errors.New("Install npm, then recheck")
		}
		return npm, args, nil
	}
	cli := filepath.Join(filepath.Dir(node), "node_modules", "npm", "bin", "npm-cli.js")
	if _, err := os.Stat(cli); err != nil {
		return "", nil, errors.New("Install npm beside Node.js, then recheck")
	}
	return node, append([]string{cli}, args...), nil
}
