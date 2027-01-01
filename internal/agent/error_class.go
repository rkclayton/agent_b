package agent

import (
	"strings"

	"harness/internal/tools"
)

// Closed vocabulary shared by declared tool failures and the legacy text fallback.
const (
	ClassExitNonzero = tools.FailureExitNonzero
	ClassInvalidArgs = tools.FailureInvalidArgs
	ClassNotFound    = tools.FailureNotFound
	ClassTimeout     = tools.FailureTimeout
	ClassDenied      = tools.FailureDenied
	ClassTooLarge    = tools.FailureTooLarge
	ClassInternal    = tools.FailureInternal
)

// classPatterns is ordered: the first match wins, so the specific reasons are
// listed before the general ones.
var classPatterns = []struct {
	class  string
	needle []string
}{
	{ClassExitNonzero, []string{"command failed\nexit="}},
	{ClassDenied, []string{"refused", "not allowed", "outside the workspace", "denied", "blocked", "permission", "unauthorized", "forbidden", "guard", "401", "403", "canceled", "cancelled"}},
	{ClassNotFound, []string{"no such file", "no such host", "cannot find", "not found", "does not exist", "connection refused", "404", "unavailable"}},
	{ClassTimeout, []string{"timeout", "timed out", "deadline exceeded"}},
	{ClassTooLarge, []string{"too large", "result exceeds", "limit reached", "max bytes"}},
	{ClassInvalidArgs, []string{"is required", "must be", "invalid argument", "unknown tool", "bad request", "note too long", "not one of", "invalid character", "unmarshal", "malformed", "decode", "parse", "not configured", "no connection"}},
}

// ToolErrorClass is only for old journal fixtures. Live calls carry a declared class or internal.
func ToolErrorClass(content string) string {
	lowered := strings.ToLower(content)
	// a tool that says first that its arguments were wrong is placed by that; what it lists
	// after (the field names a source holds) may contain any word (item 35d)
	if strings.HasPrefix(strings.TrimPrefix(lowered, "error: "), "invalid argument: ") {
		return ClassInvalidArgs
	}
	for _, entry := range classPatterns {
		for _, needle := range entry.needle {
			if strings.Contains(lowered, needle) {
				return entry.class
			}
		}
	}
	return ClassInternal
}
