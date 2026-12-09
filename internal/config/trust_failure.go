package config

import (
	"errors"
	"io/fs"
	"os"
	"runtime"
	"strings"
	"syscall"
)

// TrustFailure is why a folder offered as trusted was not kept (item 36d): the step that
// failed, a fixed word for the error's class, and the system's own words. Reason is the one
// sentence the approval card shows; Step and Class are fixed words for the journal.
type TrustFailure struct {
	Step  string // resolve, validate, save, unavailable
	Class string // logon_refused, unreachable, not_found, access_denied, read_only, invalid, unavailable, other
	Err   error
}

func (e *TrustFailure) Error() string {
	if e.Err == nil {
		return e.Step
	}
	return e.Step + ": " + e.Err.Error()
}
func (e *TrustFailure) Unwrap() error { return e.Err }

// NewTrustFailure classifies err for step; path is the file a failed save wrote, if any.
func NewTrustFailure(step string, err error, path string) *TrustFailure {
	failure := &TrustFailure{Step: step, Class: "other", Err: err}
	var errno syscall.Errno
	windows := runtime.GOOS == "windows" && errors.As(err, &errno)
	switch {
	case step == "validate":
		failure.Class = "invalid"
	case step == "unavailable":
		failure.Class = "unavailable"
	case windows && errno == 1326:
		failure.Class = "logon_refused"
	case windows && (errno == 21 || errno == 51 || errno == 53 || errno == 59 || errno == 64 || errno == 67 || errno == 1219 || errno == 1222 || errno == 1231):
		failure.Class = "unreachable"
	case errors.Is(err, fs.ErrNotExist):
		failure.Class = "not_found"
	case errors.Is(err, fs.ErrPermission):
		failure.Class = "access_denied"
		if info, statErr := os.Stat(path); step == "save" && path != "" && statErr == nil && info.Mode().Perm()&0o200 == 0 {
			failure.Class = "read_only"
		}
	}
	return failure
}

// Reason is one sentence: that the folder was not kept, the system's own words, what to do.
func (e *TrustFailure) Reason() string {
	words := ""
	var pathErr *fs.PathError
	if errors.As(e.Err, &pathErr) {
		words = pathErr.Err.Error()
	} else if e.Err != nil {
		words = e.Err.Error()
	}
	words = strings.TrimRight(strings.TrimSpace(words), ".")
	todo := map[string]string{
		"logon_refused": "open the share once in Explorer so Windows signs in to it, then choose Always again",
		"unreachable":   "reconnect the drive or share, then choose Always again",
		"not_found":     "choose Always again once the folder exists",
		"access_denied": "check the folder's permissions, or add it in Settings → Permissions",
		"read_only":     "clear the settings file's read-only flag, then choose Always again",
		"invalid":       "open Settings to correct it, then choose Always again",
		"unavailable":   "add the folder in Settings → Permissions",
	}[e.Class]
	if todo == "" {
		todo = "add the folder in Settings → Permissions"
	}
	if e.Class == "read_only" || (e.Step == "save" && e.Class == "access_denied") {
		todo = map[bool]string{true: todo, false: "check the settings file's permissions, then choose Always again"}[e.Class == "read_only"]
	}
	if words == "" {
		return "not kept as trusted; " + todo
	}
	return "not kept as trusted (" + words + "); " + todo
}
