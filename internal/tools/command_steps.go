package tools

import (
	"regexp"
	"strings"
)

// One literal PowerShell command, alone or into Select-Object, has one status: its exit.
var literalPowerShellStep = regexp.MustCompile(`(?i)^([a-z_][a-z0-9_.-]*)(?:[ \t]+(?:[a-z0-9_.:/\\@%+=,-]+|'[^'\r\n]*'))*$`)

// compoundCommand is true when a command has parts whose failures its exit code can
// hide. The command itself runs exactly as written; nothing is added to find out.
func compoundCommand(source string, powerShell, script bool) bool {
	source = strings.TrimSpace(source)
	if powerShell && strings.HasPrefix(source, "&") && !strings.HasPrefix(source, "&&") {
		source = strings.TrimSpace(source[1:]) // the call operator starts one command; it separates none
	}
	if !script {
		if !strings.ContainsAny(source, ";|&\r\n") {
			return false
		}
		return !powerShell || !onePowerShellStep(source)
	}
	return !powerShell || !literalPowerShellStep.MatchString(source)
}

// onePowerShellStep is true when every separator in source is inside quotes.
func onePowerShellStep(source string) bool {
	var quote rune
	for _, char := range source {
		switch {
		case char == '`':
			return false
		case quote != 0:
			if char == quote {
				quote = 0
			}
		case char == '\'' || char == '"':
			quote = char
		case strings.ContainsRune(";|&\r\n", char):
			return false
		}
	}
	return quote == 0
}

func commandEvidenceNote(outcome CommandOutcome) string {
	if outcome.Compound && outcome.State == "exited" && outcome.Purpose == "verification" {
		return "Intermediate steps are unverified. For independent checks, use separate invocations."
	}
	if outcome.VerificationStatus == "skipped" {
		return "Go verification was skipped."
	}
	return ""
}
