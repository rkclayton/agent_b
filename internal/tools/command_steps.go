package tools

import (
	"bytes"
	"crypto/rand"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

const maxObservedSteps = 16

// Only flat literal commands can receive the status probes. Control flow,
// expressions, and script invocation keep the original source and exit.
var literalPowerShellStep = regexp.MustCompile(`(?i)^([a-z_][a-z0-9_.-]*)(?:[ \t]+(?:[a-z0-9_.:/\\@%+=,-]+|'[^'\r\n]*'))*(?:[ \t]*\|[ \t]*Select-Object[ \t]+-(?:First|Last)[ \t]+[0-9]+)?(?:[ \t]*>[ \t]*(?:\$null|'[^'\r\n]*'|[a-z0-9_.:/\\-]+))?$`)

type CommandSteps struct {
	Status      string `json:"status"`
	Observed    int    `json:"observed,omitempty"`
	FirstFailed int    `json:"first_failed,omitempty"`
	FirstExit   *int32 `json:"first_exit,omitempty"`
}

type commandStepCapture struct {
	prefix      []byte
	pending     []byte
	expected    int
	finalSimple bool
	observed    int
	firstFailed int
	firstExit   *int32
	uncertain   bool
}

func observesPowerShellCommand(arguments []string) bool {
	if len(arguments) < 4 || !strings.EqualFold(arguments[len(arguments)-1], "-Command") {
		return false
	}
	var noProfile, nonInteractive bool
	for _, option := range arguments[1 : len(arguments)-1] {
		switch strings.ToLower(option) {
		case "-noprofile":
			noProfile = true
		case "-noninteractive":
			nonInteractive = true
		}
	}
	return noProfile && nonInteractive
}

func prepareCommandSteps(source string, powerShell, observe, script bool) (string, *commandStepCapture) {
	if !script && !strings.ContainsAny(strings.TrimSpace(source), ";|&\r\n") {
		return source, nil
	}
	capture := &commandStepCapture{}
	if !powerShell || !observe || len(source) > 4096 {
		return source, capture
	}
	steps, pipeline, literal := splitPowerShellSteps(strings.TrimSpace(source))
	if literal && len(steps) == 1 && !pipeline && (!script || literalPowerShellStep.MatchString(steps[0])) {
		return source, nil
	}
	if len(steps) < 2 || len(steps) > maxObservedSteps {
		return source, capture
	}
	names := make([]string, len(steps))
	for index, step := range steps {
		step = strings.TrimSpace(step)
		match := literalPowerShellStep.FindStringSubmatch(step)
		if !literal || match == nil || strings.Contains(step, "--%") {
			return source, capture
		}
		switch strings.ToLower(match[1]) {
		case "exit", "return", "throw", "continue", "break", "trap", "begin", "process", "end", "clean", "param", "using", "data", "dynamicparam":
			return source, capture
		}
		steps[index], names[index] = step, match[1]
	}
	var nonce [12]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return source, capture
	}
	tag := fmt.Sprintf("%x:", nonce)
	capture.prefix = []byte("\x1e" + tag)
	capture.expected = len(steps) - 1
	capture.finalSimple = !strings.Contains(steps[len(steps)-1], "|")
	var command strings.Builder
	fmt.Fprintf(&command, "if ((Get-Command -Name '%s' -ErrorAction Ignore).CommandType -eq 'Application'", names[0])
	for _, name := range names[1:] {
		fmt.Fprintf(&command, " -and (Get-Command -Name '%s' -ErrorAction Ignore).CommandType -eq 'Application'", name)
	}
	command.WriteString(") { ")
	for i, step := range steps[:capture.expected] {
		// For a native pipeline $LASTEXITCODE survives a successful Select-Object
		// or redirect. The last statement still controls the process exit.
		fmt.Fprintf(&command, "%s; [Console]::Error.Write(([string][char]30+'%s%d:'+[int]$?+':'+$LASTEXITCODE+[char]31)); ", step, tag, i+1)
	}
	command.WriteString("} else { ")
	command.WriteString(strings.Join(steps[:capture.expected], "; "))
	command.WriteString(" }; ")
	command.WriteString(steps[len(steps)-1])
	return command.String(), capture
}

func splitPowerShellSteps(source string) (steps []string, pipeline, literal bool) {
	start := 0
	var quote byte
	for index := 0; index < len(source); index++ {
		char := source[index]
		if char == '`' {
			return steps, pipeline, false
		}
		if quote != 0 {
			if char == quote {
				quote = 0
			}
			continue
		}
		switch char {
		case '\'', '"':
			quote = char
		case '|':
			pipeline = true
		case ';', '\n':
			step := strings.TrimSpace(source[start:index])
			if step != "" {
				steps = append(steps, step)
			} else if char == ';' {
				return steps, pipeline, false
			}
			start = index + 1
		}
	}
	if step := strings.TrimSpace(source[start:]); step != "" {
		steps = append(steps, step)
	}
	return steps, pipeline, quote == 0
}

// consume removes only the private frames created by this launch. A frame can
// span writes, so retain a short suffix before the user-output ring truncates.
func (c *commandStepCapture) consume(data []byte) []byte {
	if len(c.prefix) == 0 {
		return data
	}
	if len(c.pending) != 0 {
		data = append(c.pending, data...)
		c.pending = nil
	}
	var output []byte
	for len(data) > 0 {
		marker := bytes.IndexByte(data, 30)
		if marker < 0 {
			if output == nil {
				return data
			}
			return append(output, data...)
		}
		output = append(output, data[:marker]...)
		data = data[marker:]
		if len(data) < len(c.prefix) && bytes.HasPrefix(c.prefix, data) {
			c.pending = bytes.Clone(data)
			break
		}
		if !bytes.HasPrefix(data, c.prefix) {
			output = append(output, data[0])
			data = data[1:]
			continue
		}
		end := bytes.IndexByte(data, 31)
		if end < 0 && len(data) <= 64 {
			c.pending = bytes.Clone(data)
			break
		}
		if end < len(c.prefix) || end > 64 {
			c.uncertain = true
			data = data[len(c.prefix):]
			continue
		}
		c.record(string(data[len(c.prefix):end]))
		data = data[end+1:]
	}
	return output
}

func (c *commandStepCapture) record(frame string) {
	parts := strings.Split(frame, ":")
	if len(parts) != 3 {
		c.uncertain = true
		return
	}
	index, err := strconv.Atoi(parts[0])
	if err != nil || index != c.observed+1 || index > c.expected || parts[1] != "0" && parts[1] != "1" {
		c.uncertain = true
		return
	}
	c.observed++
	code, codeErr := strconv.ParseInt(parts[2], 10, 32)
	if codeErr != nil {
		c.uncertain = true
	} else if c.firstFailed == 0 && (code != 0 || parts[1] == "0") {
		c.firstFailed = index
		if code != 0 {
			exit := int32(code)
			c.firstExit = &exit
		}
	}
}

func (b *lockedBuffer) commandSteps(outcome CommandOutcome) *CommandSteps {
	b.mu.Lock()
	defer b.mu.Unlock()
	c := b.steps
	if c == nil || !outcome.Terminal() || outcome.State == "launch_failed" {
		return nil
	}
	status := "unknown"
	if c.firstFailed > 0 {
		status = "failed"
		if outcome.processSucceeded() {
			status = "mixed"
		}
	} else if outcome.State == "exited" && c.expected > 0 && c.observed == c.expected && c.finalSimple && !c.uncertain {
		status = "observed"
	}
	return &CommandSteps{Status: status, Observed: c.observed, FirstFailed: c.firstFailed, FirstExit: c.firstExit}
}

func commandEvidenceNote(outcome CommandOutcome) string {
	if outcome.Steps != nil {
		steps := outcome.Steps
		if steps.FirstFailed != 0 {
			if steps.FirstExit != nil {
				return fmt.Sprintf("Step %d failed (native exit %d).", steps.FirstFailed, *steps.FirstExit)
			}
			return fmt.Sprintf("Step %d failed.", steps.FirstFailed)
		}
		if steps.Status == "unknown" && outcome.State == "exited" && outcome.Purpose == "verification" {
			return "Intermediate steps are unverified. For independent checks, use separate invocations."
		}
	}
	if outcome.VerificationStatus == "skipped" {
		return "Go verification was skipped."
	}
	return ""
}
