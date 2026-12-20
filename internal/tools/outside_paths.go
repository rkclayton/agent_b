package tools

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"harness/internal/session"
)

// literalAbsolutePath finds Windows absolute paths written literally in a
// command or script: a drive path or a UNC path, up to a quote, whitespace or a
// shell separator. A UNC server name starts with a letter or digit and is
// followed by one separator and a share: `'\\.git\\'` and
// `'\\bTODO\\b'` are regex escapes, not servers.
var literalAbsolutePath = regexp.MustCompile(`(?i)(?:\b[a-z]:[\\/]|\\\\[a-z0-9][a-z0-9._$-]*[\\/][^\\/"'\x60\s])[^"'\x60\s;|<>()\[\]{},]*`)

// quotedAbsolutePath is an absolute path inside quotes, which may hold spaces.
var quotedAbsolutePath = regexp.MustCompile(`(?i)["']((?:[a-z]:[\\/]|\\\\[a-z0-9][a-z0-9._$-]*[\\/][^\\/"'\r\n])[^"'\r\n]*)["']`)

// literalPaths are the quoted absolute paths whole, then the unquoted ones.
func literalPaths(source string) []string {
	paths := []string{}
	for _, match := range quotedAbsolutePath.FindAllStringSubmatch(source, -1) {
		if windowsCouldOpenLiteral(match[1]) {
			paths = append(paths, match[1])
		}
	}
	rest := quotedAbsolutePath.ReplaceAllString(source, " ")
	for _, indexes := range literalAbsolutePath.FindAllStringIndex(rest, -1) {
		candidate := rest[indexes[0]:indexes[1]]
		if (indexes[0] > 0 && rest[indexes[0]-1] == '\\') || !windowsCouldOpenLiteral(candidate) {
			continue
		}
		paths = append(paths, candidate)
	}
	return paths
}

func windowsCouldOpenLiteral(candidate string) bool {
	if dosDevicePath(candidate) {
		return false
	}
	for index := 2; index+1 < len(candidate); index++ {
		if candidate[index] == ':' && (candidate[index+1] == '\\' || candidate[index+1] == '/') {
			return false
		}
	}
	return true
}

const dosCommandDeviceNames = `(?:nul|con|prn|aux|com[1-9]|lpt[1-9])`

var dosCommandDevice = regexp.MustCompile(`(?i)^` + dosCommandDeviceNames + `:?$`)

func dosDevicePath(path string) bool {
	return !strings.HasPrefix(path, `\\`) && dosCommandDevice.MatchString(path[strings.LastIndexAny(path, `\/`)+1:])
}

// outsideLiteralPaths lists the absolute paths a command or script names that
// lie outside the chat's own folder and the registered repositories it may work in
// . An executable's path is not a file the script reads, so a path
// to an .exe that exists as a file is left alone; .cmd and .bat are text a
// script can read and are not (cold review: "win.ini .exe" and
// "id_rsa#.exe" rode that exemption). Paths built at runtime are not seen:
// The card governs recognized literal paths; the OS controls actual access.
func outsideLiteralPaths(source string, s *session.Session) []string {
	roots := []string{s.Workspace}
	seen := map[string]bool{}
	outside := []string{}
	for _, match := range literalPaths(source) {
		// Clean first: trimming a sentence's full stop before cleaning turned
		// `C:\ws\chat\..` into the folder itself.
		candidate := filepath.Clean(match)
		if strings.HasSuffix(candidate, ".") && !strings.HasSuffix(candidate, "..") {
			candidate = filepath.Clean(strings.TrimSuffix(candidate, "."))
		}
		if strings.EqualFold(filepath.Ext(candidate), ".exe") {
			if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
				continue
			}
		}
		inside := false
		for _, root := range roots {
			if root != "" && pathInsideRoot(root, candidate) {
				inside = true
				break
			}
		}
		if !inside && !seen[strings.ToLower(candidate)] {
			seen[strings.ToLower(candidate)] = true
			outside = append(outside, candidate)
		}
	}
	return outside
}

func pathInsideRoot(root, candidate string) bool {
	return session.PathWithin(root, candidate)
}

// outsideReadReason is the card's reason for a command or script that names
// paths outside the folder, or "" when it names none.
func outsideReadReason(source string, s *session.Session) string {
	paths := outsideLiteralPaths(source, s)
	if len(paths) == 0 {
		return ""
	}
	// Every path is named, up to a bound, so one cannot hide behind three.
	if len(paths) > 12 {
		paths = append(paths[:12], fmt.Sprintf("and %d more", len(paths)-12))
	}
	return "names a path outside the folder: " + strings.Join(paths, ", ")
}
