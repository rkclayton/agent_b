package tools

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"syscall"

	"harness/internal/attachment"
	"harness/internal/failure"
	"harness/internal/memory"
	"harness/internal/session"
)

// These are the class values accepted by the tool-result wire contract.
const (
	FailureExitNonzero = "exit_nonzero"
	FailureInvalidArgs = "invalid_args"
	FailureNotFound    = "not_found"
	FailureTimeout     = "timeout"
	FailureDenied      = "denied"
	FailureTooLarge    = "too_large"
	FailureInternal    = "internal"
)

func ValidFailureClass(class string) bool {
	switch class {
	case FailureExitNonzero, FailureInvalidArgs, FailureNotFound, FailureTimeout, FailureDenied, FailureTooLarge, FailureInternal, "network", "cancelled", "parse", "unavailable", "bad_request":
		return true
	}
	return false
}

type toolFailure struct {
	class string
	cause error
}

func (e *toolFailure) Error() string { return e.cause.Error() }
func (e *toolFailure) Unwrap() error { return e.cause }

func failuref(class, format string, args ...any) error {
	return &toolFailure{class, fmt.Errorf(format, args...)}
}

func causeClass(err error, fallback string) string {
	var declared *toolFailure
	switch {
	case errors.As(err, &declared):
		return declared.class
	case errors.Is(err, fs.ErrPermission), errors.Is(err, context.Canceled):
		return FailureDenied
	case errors.Is(err, context.DeadlineExceeded), os.IsTimeout(err):
		return FailureTimeout
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, exec.ErrNotFound), errors.Is(err, session.ErrRetainedResultUnavailable):
		return FailureNotFound
	case errors.Is(err, attachment.ErrTooLarge), errors.Is(err, session.ErrSkillStateQuota):
		return FailureTooLarge
	case errors.Is(err, memory.ErrInvalidWrite), errors.Is(err, fs.ErrInvalid), errors.Is(err, syscall.ENOTDIR), errors.Is(err, syscall.EISDIR):
		return FailureInvalidArgs
	}
	return fallback
}

func declareCause(err error, fallback string) error {
	var declared *toolFailure
	if errors.As(err, &declared) {
		return err
	}
	class := causeClass(err, fallback)
	switch {
	case errors.Is(err, session.ErrRetainedResultUnavailable):
		err = fmt.Errorf("%w; use a saved result ID from this chat", err)
	case errors.Is(err, exec.ErrNotFound):
		err = fmt.Errorf("%w; check that the configured executable is installed", err)
	case errors.Is(err, fs.ErrNotExist):
		err = fmt.Errorf("%w; check the path and use an existing file or directory", err)
	case errors.Is(err, fs.ErrPermission):
		err = fmt.Errorf("%w; choose a location accessible to the current account", err)
	case errors.Is(err, attachment.ErrTooLarge):
		err = fmt.Errorf("%w; select a smaller document or archive", err)
	case errors.Is(err, session.ErrSkillStateQuota):
		err = fmt.Errorf("%w; reduce the size of the skill state write", err)
	}
	return &toolFailure{class, err}
}

func declaredClass(err error) string {
	var declared *toolFailure
	if errors.As(err, &declared) {
		return declared.class
	}
	if code := failure.Code(err); code != "unknown" {
		return causeClass(err, failure.Lookup(code).Class)
	}
	return causeClass(err, "")
}
