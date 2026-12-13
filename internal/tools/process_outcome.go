package tools

import (
	"crypto/sha256"
	"fmt"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"

	"harness/internal/memory"
	"harness/internal/session"
)

const processTailLimit = 4096

type CommandOutcome struct {
	ID                 string               `json:"id,omitempty"`
	Run                string               `json:"run,omitempty"`
	State              string               `json:"state"`
	Purpose            string               `json:"purpose"`
	Operation          string               `json:"operation,omitempty"`
	RetryKey           string               `json:"retry_key,omitempty"`
	Diagnostic         string               `json:"diagnostic_hash,omitempty"`
	RetryTarget        string               `json:"-"`
	RetryScope         string               `json:"-"`
	Verification       *memory.Prerequisite `json:"-"`
	Exit               *int64               `json:"exit,omitempty"`
	NativeExit         *uint32              `json:"native_exit,omitempty"`
	ElapsedMS          int64                `json:"elapsed_ms"`
	Retained           int64                `json:"retained_from,omitempty"`
	Next               int64                `json:"next,omitempty"`
	WaitTimedOut       bool                 `json:"wait_timed_out,omitempty"`
	OutputState        string               `json:"output_state,omitempty"`
	VerificationStatus string               `json:"verification_status,omitempty"`
	Steps              *CommandSteps        `json:"steps,omitempty"`
	ExecutionIdentity  ExecutionIdentity    `json:"-"`
}

func (out CommandOutcome) Terminal() bool {
	return out.State != "launched" && out.State != "running"
}

func (out CommandOutcome) Passed() bool {
	return out.processSucceeded() && out.VerificationStatus != "skipped" &&
		(out.Steps == nil || out.Steps.Status == "observed")
}

func (out CommandOutcome) processSucceeded() bool {
	return out.State == "exited" && out.Exit != nil && *out.Exit == 0
}

func (out CommandOutcome) Failed() bool {
	return out.Terminal() && (!out.processSucceeded() || out.Steps != nil && out.Steps.FirstFailed > 0)
}

func commandPurpose(args map[string]any) string {
	value, _ := args["intent"].(string)
	switch value {
	case "verification":
		return "verification"
	case "inspection":
		return "inspection"
	default:
		return "execution"
	}
}

func commandIntentSchema() map[string]any {
	return map[string]any{"type": "string", "description": "Distinguish a verification from execution or inspection in the recovery record.",
		"enum": []string{"execution", "inspection", "verification"}}
}

func CommandOperation(command string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(command)))
	return fmt.Sprintf("%x", sum[:12])
}

func commandExit(out *CommandOutcome, exit int) {
	code := int64(exit)
	if runtime.GOOS == "windows" {
		native := uint32(exit)
		out.NativeExit = &native
		code = int64(int32(native))
	}
	out.Exit = &code
}

func mergeCommandOutcome(metadata map[string]any, outcome CommandOutcome) map[string]any {
	if metadata == nil {
		metadata = make(map[string]any)
	}
	metadata["command_outcome"] = outcome
	return metadata
}

func annotateCommandOutcome(detail *CallDetail, item *session.Session, args map[string]any, command, workspace, scope string, launch *directLaunch) {
	if outcome, ok := detail.Metadata["command_outcome"].(CommandOutcome); ok {
		outcome.Run, outcome.Purpose, outcome.Operation = item.Snapshot().Run.RunID, commandPurpose(args), CommandOperation(command)
		outcome.RetryScope = scope
		verified := outcome.Passed() && outcome.Purpose == "verification"
		if verified && outcome.Steps == nil && skippedGoVerification(command, launch, detail.Content) {
			outcome.VerificationStatus = "skipped"
			verified = false
		}
		if note := commandEvidenceNote(outcome); note != "" {
			detail.Content = strings.TrimSpace(detail.Content + "\n" + note)
		}
		if launch != nil {
			outcome.RetryKey, outcome.RetryTarget = launch.retryKey(scope), retryTargetName(launch.resolved)
			if verified {
				outcome.Verification = verifiedProjectTarget(launch.verificationTarget(), workspace, scope, outcome.Operation)
			}
		} else {
			outcome.RetryKey, outcome.RetryTarget = retryOperation(command, workspace, scope)
			if verified {
				outcome.Verification = verifiedProjectCommand(command, workspace, scope)
			}
		}
		if outcome.Failed() {
			diagnostic := detail.Content
			if diagnostic == "" && detail.Err != nil {
				diagnostic = detail.Err.Error()
			}
			outcome.Diagnostic = retryDiagnostic(diagnostic)
		}
		detail.Metadata["command_outcome"] = outcome
	}
}

func skippedGoVerification(command string, launch *directLaunch, output string) bool {
	return goVerificationCommand(command, launch) && onlySkippedGoTests(output)
}

func goVerificationCommand(command string, launch *directLaunch) bool {
	var program string
	var args []string
	if launch != nil {
		program, args = launch.resolved, launch.arguments
	} else {
		words := shellPolicyTokens(command)
		if len(words) == 0 {
			return false
		}
		program, args = words[0], words[1:]
	}
	return strings.TrimSuffix(shellCommandName(program), ".exe") == "go" && len(args) > 0 && args[0] == "test"
}

func onlySkippedGoTests(output string) bool {
	return !strings.Contains(output, "--- PASS:") &&
		(strings.Contains(output, "--- SKIP:") || strings.Contains(output, "[no tests to run]") || strings.Contains(output, "[no test files]"))
}

func (item *managedProcess) outcome() CommandOutcome {
	item.mu.Lock()
	defer item.mu.Unlock()
	state, ended := item.state, item.ended
	if ended.IsZero() {
		ended = time.Now()
	}
	out := CommandOutcome{ID: item.id, Run: item.runID, State: state, Purpose: item.purpose,
		Operation: item.operation, RetryKey: item.retryKey, RetryTarget: item.target, RetryScope: item.scope,
		ElapsedMS: ended.Sub(item.started).Milliseconds(), ExecutionIdentity: item.executionIdentity}
	if !item.ended.IsZero() && item.err == nil {
		commandExit(&out, item.exit)
	}
	out.Retained, out.Next = item.output.processBounds()
	if item.verificationSkipped {
		out.VerificationStatus = "skipped"
	}
	out.Steps = item.output.commandSteps(out)
	if out.Failed() && out.Next > 0 {
		out.Diagnostic = retryDiagnostic(item.output.readProcess(0, true, false).text)
	}
	return out
}

func (b *lockedBuffer) processBounds() (int64, int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.total - int64(b.size), b.total
}

type processRead struct {
	text               string
	base, offset, next int64
	state              string
}

func (b *lockedBuffer) readProcess(offset int64, tail, live bool) processRead {
	b.mu.Lock()
	defer b.mu.Unlock()
	base, total := b.total-int64(b.size), b.total
	read := processRead{base: base, offset: offset, next: total, state: "available"}
	if tail {
		read.offset = max(base, total-processTailLimit)
		if read.offset > base {
			read.state = "tail"
		}
	} else if offset > total {
		read.offset, read.state = total, "out_of_range"
		return read
	} else if offset < base {
		read.offset, read.state = base, "clipped"
	}
	if read.offset == total {
		read.state = "empty"
		return read
	}
	for read.offset < total && !utf8.RuneStart(b.ring[(b.start+int(read.offset-base))%len(b.ring)]) {
		read.offset++
		read.state = "clipped"
	}
	length := int(total - read.offset)
	out := make([]byte, length)
	index := (b.start + int(read.offset-base)) % len(b.ring)
	copied := copy(out, b.ring[index:])
	copy(out[copied:], b.ring[:length-copied])
	if live && len(out) > 0 {
		start := len(out) - 1
		for start > 0 && len(out)-start < utf8.UTFMax && !utf8.RuneStart(out[start]) {
			start--
		}
		if utf8.RuneStart(out[start]) && !utf8.FullRune(out[start:]) {
			read.next -= int64(len(out) - start)
			out = out[:start]
			if len(out) == 0 {
				read.state = "partial_rune"
			}
		}
	}
	for _, secret := range b.loginSecrets {
		if secret != "" {
			out = []byte(strings.ReplaceAll(string(out), secret, "[redacted]"))
		}
	}
	read.text = sanitizeProcessOutput(string(out))
	return read
}

func sanitizeProcessOutput(text string) string {
	return strings.Map(func(r rune) rune {
		if r < 32 && r != '\n' && r != '\r' && r != '\t' || r >= 127 && r <= 159 {
			return -1
		}
		return r
	}, cleanConsoleOutput(text))
}

func (r processRead) limits() string {
	return fmt.Sprintf("offset=%d next=%d retained_from=%d dropped=%d output=%s", r.offset, r.next, r.base, r.base, r.state)
}
