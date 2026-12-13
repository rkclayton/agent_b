package agent

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"harness/internal/events"
	"harness/internal/llm"
	"harness/internal/session"
	"harness/internal/tools"
)

const recoveryRecordBytes = 16384
const recoveryItems = 6

type runRecovery struct {
	Version          int                       `json:"version"`
	Task             string                    `json:"task,omitempty"`
	Objective        string                    `json:"objective,omitempty"`
	Steering         string                    `json:"steering,omitempty"`
	SteeringEvidence string                    `json:"steering_evidence,omitempty"`
	Results          []recoveryResult          `json:"results,omitempty"`
	Checks           []recoveryCheck           `json:"checks,omitempty"`
	Failures         []recoveryFailure         `json:"failures,omitempty"`
	Commands         []recoveryCommand         `json:"commands,omitempty"`
	Compact          *events.CompactionFailure `json:"compaction_failure,omitempty"`
}

type recoveryCommand struct {
	tools.CommandOutcome
	Evidence   string `json:"evidence"`
	Output     string `json:"output,omitempty"`
	NextAction string `json:"next_action,omitempty"`
}

type recoveryResult struct {
	ID       string              `json:"id"`
	Path     string              `json:"path,omitempty"`
	Unit     string              `json:"unit"`
	Evidence string              `json:"evidence"`
	Ranges   []tools.ResultRange `json:"delivered"`
	Next     int                 `json:"next,omitempty"`
	End      bool                `json:"end,omitempty"`
	EndAt    int                 `json:"end_at,omitempty"`
	State    string              `json:"state,omitempty"`
}

type recoveryCheck struct {
	Operation string `json:"operation"`
	Key       string `json:"operation_key,omitempty"`
	Evidence  string `json:"evidence"`
	Status    string `json:"status"`
	Basis     string `json:"basis"`
}

type recoveryAttempt struct {
	Evidence string `json:"evidence"`
	Args     string `json:"arguments_hash"`
	Changed  bool   `json:"changed,omitempty"`
}

type recoveryFailure struct {
	Run       string                `json:"run"`
	Operation string                `json:"operation"`
	Key       string                `json:"operation_key"`
	Attempts  []recoveryAttempt     `json:"attempts"`
	Count     int                   `json:"attempt_count"`
	Next      string                `json:"next_action,omitempty"`
	Resolved  string                `json:"resolved_by,omitempty"`
	Cause     string                `json:"cause,omitempty"`
	Target    string                `json:"target,omitempty"`
	Command   *tools.CommandOutcome `json:"command,omitempty"`
	Output    string                `json:"output,omitempty"`
}

func openRecovery(s *session.Session) runRecovery {
	dir := s.RecoveryRecordDirectory()
	if dir == "" {
		return runRecovery{Version: 1}
	}
	path := filepath.Join(dir, "recovery.json")
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > recoveryRecordBytes {
		return runRecovery{Version: 1}
	}
	file, err := os.Open(path)
	if err != nil {
		return runRecovery{Version: 1}
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return runRecovery{Version: 1}
	}
	body, err := io.ReadAll(io.LimitReader(file, recoveryRecordBytes+1))
	var record runRecovery
	if err != nil || len(body) > recoveryRecordBytes || json.Unmarshal(body, &record) != nil || record.Version != 1 {
		return runRecovery{Version: 1}
	}
	return record
}

func (h runRecovery) active() bool {
	return len(h.Results) > 0 || len(h.Failures) > 0 || len(h.Checks) > 0 || len(h.Commands) > 0 || h.Compact != nil
}

func (h runRecovery) needsRecovery() bool {
	if len(h.Results) > 0 || h.Compact != nil {
		return true
	}
	for _, failure := range h.Failures {
		if failure.Resolved == "" {
			return true
		}
	}
	for _, command := range h.Commands {
		if !command.Terminal() {
			return true
		}
	}
	return false
}

func (h runRecovery) continuation() bool {
	words := strings.ToLower(strings.TrimSpace(h.Steering))
	for _, verb := range []string{"go", "continue", "resume", "retry"} {
		if words == verb || strings.HasPrefix(words, verb+" ") {
			return true
		}
	}
	return strings.HasPrefix(words, "revise:")
}

func (h *runRecovery) begin(pin, runID string, messages []events.Message) {
	for _, message := range messages {
		if message.ID == pin {
			words := strings.ToLower(strings.TrimSpace(message.Content))
			if words == "new task" || strings.HasPrefix(words, "new task:") || strings.HasPrefix(words, "new task.") {
				*h = runRecovery{Version: 1}
			}
			if h.Task == "" {
				h.Task, h.Objective = pin, recoveryUserText(message.Content)
			}
		} else if message.ID == h.Task && h.Objective == "" {
			h.Objective = recoveryUserText(message.Content)
		}
	}
	for index := len(messages) - 1; index >= 0; index-- {
		if messages[index].Role == "user" {
			h.Steering, h.SteeringEvidence = recoveryUserText(messages[index].Content), messages[index].ID
			break
		}
	}
	for index := range h.Commands {
		command := &h.Commands[index]
		if command.Run == runID || command.ID == "" {
			continue
		}
		command.Output = "unavailable"
		if !command.Terminal() {
			command.State = "unknown"
			command.NextAction = "read_back_before_retry"
			h.recordCommandFailure(*command)
		}
	}
	for index := range h.Failures {
		failure := &h.Failures[index]
		if failure.Run != runID && failure.Output == "process_read" {
			failure.Output = "unavailable"
		}
	}
	if pin != h.Task && !h.needsRecovery() && !h.continuation() {
		steering, evidence := h.Steering, h.SteeringEvidence
		*h = runRecovery{Version: 1, Task: pin, Objective: steering, Steering: steering, SteeringEvidence: evidence}
	}
}

func recoveryUserText(value string) string {
	value = strings.TrimSpace(value)
	if len(value) > 512 {
		value = strings.ToValidUTF8(value[:512], "") + "…"
	}
	return value
}

// journalRecovery writes the run's recovery record into the chat once, at the run's
// start and after a compaction, when there is one to show and it differs from the last
// one written. Item 35b: it used to be rebuilt at the end of every request and moved
// ahead of the user's message, so every recorded failure changed text the server had
// already read. Written once, it is sent where it was written, as every note is.
func (x *runState) journalRecovery() {
	if !x.showRecovery {
		return
	}
	note := x.recovery.note()
	if note == "" {
		return
	}
	// what the model is told from here; tellRecoveryChanges adds only what changes
	x.toldFailures = map[string]string{}
	for _, failure := range x.recovery.Failures {
		x.toldFailures[failure.Key] = recoveryFailureNoticeKey(failure)
	}
	messages := x.s.RunMessages()
	for index := len(messages) - 1; index >= 0; index-- {
		if messages[index].Role == llm.RoleHarness && strings.HasPrefix(messages[index].Content, events.RecoveryNoteHeader) {
			if messages[index].Content == note {
				return
			}
			break
		}
	}
	x.r.appendHarnessLine(x.ctx, x.connection, x.s, x.runID, x.turn, note)
}

// recoveryUpdateHeader opens the line that tells the model, at the end of the chat,
// which recorded failures changed during a run that was shown its record.
const recoveryUpdateHeader = "Recorded run recovery update. Failures whose state changed since the record above."

// tellRecoveryChanges appends one short line naming the failures that changed since the
// model was last told, when this run was shown its record. The record itself is not
// written again: its other parts matter after a compaction or a restart, and are
// shown then.
func (x *runState) tellRecoveryChanges() {
	if !x.showRecovery || x.toldFailures == nil {
		return
	}
	var changed []recoveryFailure
	for _, failure := range x.recovery.Failures {
		fingerprint := recoveryFailureNoticeKey(failure)
		if x.toldFailures[failure.Key] != fingerprint {
			changed = append(changed, failure)
			x.toldFailures[failure.Key] = fingerprint
		}
	}
	if len(changed) == 0 {
		return
	}
	data, err := json.Marshal(map[string]any{"failures": changed})
	if err != nil || len(data) > recoveryRecordBytes {
		return
	}
	x.r.appendHarnessLine(x.ctx, x.connection, x.s, x.runID, x.turn, recoveryUpdateHeader+"\n"+string(data))
}

func recoveryFailureNoticeKey(failure recoveryFailure) string {
	if failure.Command != nil && failure.Command.RetryKey != "" {
		return failure.Key + ":" + failure.Resolved
	}
	data, _ := json.Marshal(failure)
	return string(data)
}

func (x *runState) saveRecovery() {
	if !x.recovery.active() {
		return
	}
	if err := x.recovery.save(x.s); err != nil {
		x.r.bus.Publish(events.New(events.Error, x.s.ID, x.runID, map[string]any{"where": "run_recovery", "message": "Could not save the chat recovery record."}))
	}
}

func (h runRecovery) save(s *session.Session) error {
	dir := s.RecoveryRecordDirectory()
	if dir == "" {
		return nil
	}
	data, err := json.Marshal(h)
	if err != nil {
		return err
	}
	if len(data) > recoveryRecordBytes {
		return fmt.Errorf("recovery record exceeds its byte limit")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".recovery-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(data)
	closeErr := file.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(file.Name(), filepath.Join(dir, "recovery.json"))
}

func (h runRecovery) note() string {
	if !h.active() {
		return ""
	}
	data, err := json.Marshal(h)
	if err != nil || len(data) > recoveryRecordBytes {
		return ""
	}
	return events.RecoveryNoteHeader + "\n" + string(data)
}

func (h *runRecovery) compactionResults(chat *session.Session) []events.CompactionResult {
	result := make([]events.CompactionResult, 0, len(h.Results))
	for index := range h.Results {
		saved := &h.Results[index]
		if !session.IsRetainedResultPath(saved.ID) {
			continue
		}
		if saved.State != "unavailable" && chat.RetainedResultAvailable(saved.ID) {
			saved.Path = saved.ID
		} else {
			saved.Path, saved.State, saved.Next = "", "unavailable", 0
		}
		result = append(result, events.CompactionResult{Reference: saved.Evidence, Path: saved.Path, State: saved.State})
	}
	return result
}

func (h *runRecovery) recordReceipt(receipt tools.ResultReceipt, evidence string) {
	index := -1
	for i, result := range h.Results {
		if result.ID == receipt.ID && result.Unit == receipt.Unit {
			index = i
			break
		}
	}
	if index < 0 {
		if len(h.Results) == recoveryItems {
			h.Results = h.Results[1:]
		}
		h.Results = append(h.Results, recoveryResult{ID: receipt.ID, Unit: receipt.Unit})
		index = len(h.Results) - 1
	}
	result := &h.Results[index]
	result.Evidence = evidence
	if session.IsRetainedResultPath(receipt.ID) {
		result.Path = receipt.ID
	}
	result.State = ""
	if receipt.End {
		result.EndAt = receipt.Requested.Start
		if n := len(receipt.Delivered); n > 0 {
			result.EndAt = receipt.Delivered[n-1].End
		}
	}
	ranges := append(append([]tools.ResultRange(nil), result.Ranges...), receipt.Delivered...)
	sort.Slice(ranges, func(i, j int) bool { return ranges[i].Start < ranges[j].Start })
	result.Ranges = result.Ranges[:0]
	for _, span := range ranges {
		n := len(result.Ranges)
		if n > 0 && span.Start <= result.Ranges[n-1].End {
			result.Ranges[n-1].End = max(result.Ranges[n-1].End, span.End)
		} else if n < recoveryItems {
			result.Ranges = append(result.Ranges, span)
		}
	}
	result.Next = 1
	if len(result.Ranges) > 0 && result.Ranges[0].Start == 1 {
		result.Next = result.Ranges[0].End
	}
	result.End = result.EndAt > 0 && result.Next >= result.EndAt
	if result.End {
		result.Next = 0
	}
}

func recoveryFingerprint(value string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(value)))[:24]
}

func (h *runRecovery) recordCheck(check recoveryCheck) {
	if len(h.Checks) == recoveryItems {
		replace := -1
		for index, previous := range h.Checks {
			if previous.Status != "failed" {
				replace = index
				break
			}
		}
		if replace < 0 {
			if check.Status == "passed" {
				return
			}
			replace = 0
		}
		h.Checks = append(h.Checks[:replace], h.Checks[replace+1:]...)
	}
	h.Checks = append(h.Checks, check)
}

func (h *runRecovery) recordCommandFailure(command recoveryCommand) {
	if command.Purpose == "inspection" || !command.Terminal() || !command.Passed() && !command.Failed() {
		return
	}
	key := commandRecoveryKey(command.CommandOutcome)
	for index := range h.Failures {
		failure := &h.Failures[index]
		sameVerifiedOperation := command.Passed() && command.RetryKey != "" && failure.Command != nil &&
			failure.Command.Purpose == command.Purpose && failure.Command.RetryKey == command.RetryKey
		if (failure.Key != key && !sameVerifiedOperation) || failure.Resolved != "" {
			continue
		}
		if command.Passed() {
			failure.Resolved, failure.Next = command.Evidence, ""
			for check := range h.Checks {
				if h.Checks[check].Key == failure.Key {
					h.Checks[check].Status = "resolved"
				}
			}
		} else {
			failure.recordAttempt(command.Evidence, commandAttemptKey(command.CommandOutcome))
			failure.Cause = commandCause(command.CommandOutcome)
			failure.Command, failure.Output = &command.CommandOutcome, command.Output
			if command.NextAction == "read_back_before_retry" {
				failure.Next = command.NextAction
			}
		}
		if !command.Passed() {
			return
		}
	}
	if command.Failed() {
		failure := recoveryFailure{Run: command.Run, Operation: "command", Key: key, Cause: commandCause(command.CommandOutcome),
			Command: &command.CommandOutcome, Output: command.Output, Target: command.RetryTarget}
		failure.recordAttempt(command.Evidence, commandAttemptKey(command.CommandOutcome))
		if command.NextAction == "read_back_before_retry" {
			failure.Next = command.NextAction
		}
		if len(h.Failures) == recoveryItems {
			h.Failures = h.Failures[1:]
		}
		h.Failures = append(h.Failures, failure)
	}
}

func commandAttemptKey(out tools.CommandOutcome) string {
	if out.RetryKey != "" {
		return out.RetryKey
	}
	return out.Operation
}

func commandRecoveryKey(out tools.CommandOutcome) string {
	key := "command\x00" + out.Purpose + "\x00" + commandAttemptKey(out)
	if out.RetryKey != "" && out.Failed() {
		key += "\x00" + commandCause(out) + "\x00" + commandFailureSignature(out)
	}
	return recoveryFingerprint(key)
}

func commandFailureSignature(out tools.CommandOutcome) string {
	switch out.State {
	case "exited":
		if out.Exit != nil && *out.Exit != 0 {
			return fmt.Sprintf("exit:%d:%s", *out.Exit, out.Diagnostic)
		}
	case "timed_out", "launch_failed":
		return out.State + ":" + out.Diagnostic
	}
	return ""
}

func commandRetryNext(out tools.CommandOutcome) string {
	switch out.State {
	case "launch_failed":
		return "Check the executable and working directory before trying again."
	case "timed_out":
		return "Check the last observed progress and the prerequisite for the blocked step."
	default:
		return "Inspect the cited result and verify the failed prerequisite."
	}
}

func (h *runRecovery) priorCommandEvidence(out tools.CommandOutcome, runID string) string {
	key := commandRecoveryKey(out)
	for _, failure := range h.Failures {
		if failure.Key == key && failure.Run != runID && failure.Resolved == "" && len(failure.Attempts) > 0 {
			return failure.Attempts[0].Evidence
		}
	}
	return ""
}

func commandCause(outcome tools.CommandOutcome) string {
	if outcome.Steps != nil && outcome.Steps.FirstFailed > 0 {
		return "command_step_failed"
	}
	if outcome.State == "exited" && outcome.Failed() {
		return "nonzero_exit"
	}
	return outcome.State
}

func (x *runState) recordProcessOutcome(outcome tools.CommandOutcome, evidence string) bool {
	if x.processEvidence == nil {
		x.processEvidence = make(map[string]string)
	}
	if evidence == "" {
		evidence = x.processEvidence[outcome.ID]
	}
	if evidence == "" {
		return false
	}
	x.processEvidence[outcome.ID] = evidence
	if outcome.Terminal() {
		if x.processTerminal[outcome.ID] {
			return false
		}
		if x.processTerminal == nil {
			x.processTerminal = make(map[string]bool)
		}
		x.processTerminal[outcome.ID] = true
		if len(x.processOrder) == 64 {
			old := x.processOrder[0]
			x.processOrder = x.processOrder[1:]
			delete(x.processTerminal, old)
			delete(x.processEvidence, old)
		}
		x.processOrder = append(x.processOrder, outcome.ID)
	}
	x.recordCommand(outcome, evidence)
	return true
}

func (x *runState) recordCommand(outcome tools.CommandOutcome, evidence string) {
	h := &x.recovery
	record := recoveryCommand{CommandOutcome: outcome, Evidence: evidence}
	if outcome.ID != "" {
		record.Output = "process_read"
	}
	if outcome.State == "unknown" || outcome.State == "interrupted" || outcome.State == "cancelled" || outcome.State == "timed_out" {
		record.NextAction = "read_back_before_retry"
	} else if outcome.Failed() {
		record.NextAction = "inspect_evidence"
	}
	for index, old := range h.Commands {
		if outcome.ID != "" && old.ID == outcome.ID && old.Run == outcome.Run {
			h.Commands = append(h.Commands[:index], h.Commands[index+1:]...)
			break
		}
	}
	if len(h.Commands) == recoveryItems {
		h.Commands = h.Commands[1:]
	}
	h.Commands = append(h.Commands, record)
	h.recordCommandFailure(record)
	if outcome.Terminal() && outcome.Purpose == "verification" {
		status, basis := "unknown", "process_exit"
		switch {
		case outcome.VerificationStatus == "skipped":
			status, basis = "skipped", "test_status"
		case outcome.Steps != nil && outcome.Steps.FirstFailed > 0:
			status, basis = "failed", "step_status"
		case outcome.Failed():
			status = "failed"
		case outcome.Passed():
			status = "passed"
			if outcome.Steps != nil {
				basis = "step_status"
			}
		}
		key := commandRecoveryKey(outcome)
		h.recordCheck(recoveryCheck{Operation: "command", Key: key, Evidence: evidence, Status: status, Basis: basis})
	}
}

func (x *runState) cleanupRunProcesses(reason string) {
	state := "interrupted"
	switch reason {
	case "wall_clock":
		state = "timed_out"
	case "user", "stopped", "stopped_by_user", "cancelled", "canceled":
		state = "cancelled"
	}
	changed := false
	for _, outcome := range x.r.tools.FinishRunProcesses(x.s.ID, x.runID, state) {
		changed = x.recordProcessOutcome(outcome, "") || changed
	}
	for index := range x.recovery.Commands {
		command := &x.recovery.Commands[index]
		if command.Run == x.runID && command.Output == "process_read" {
			command.Output = "unavailable"
			changed = true
		}
	}
	for index := range x.recovery.Failures {
		failure := &x.recovery.Failures[index]
		if failure.Command != nil && failure.Command.Run == x.runID && failure.Output == "process_read" {
			failure.Output = "unavailable"
			changed = true
		}
	}
	if changed {
		x.saveRecovery()
	}
}

func (x *runState) recordToolRecovery(item runToolResult, evidence string) bool {
	h := &x.recovery
	receipts, _ := item.metadata["read_receipts"].([]tools.ResultReceipt)
	for _, receipt := range receipts {
		h.recordReceipt(receipt, evidence)
	}
	if item.metadata["retained_result_status"] == "unavailable" {
		for index := range h.Results {
			if h.Results[index].ID == item.args["path"] {
				h.Results[index].Path, h.Results[index].State, h.Results[index].Next = "", "unavailable", 0
			}
		}
	}
	if item.argErr != nil {
		return len(receipts) > 0
	}
	if outcome, ok := item.metadata["command_outcome"].(tools.CommandOutcome); ok {
		if item.call.Name == "process" {
			changed := x.recordProcessOutcome(outcome, evidence)
			if changed {
				x.noteProjectVerification(outcome, evidence)
			}
			return changed || len(receipts) > 0
		}
		x.recordCommand(outcome, evidence)
		x.noteProjectVerification(outcome, evidence)
		return true
	}
	if outcomes, ok := item.metadata["command_outcomes"].([]tools.CommandOutcome); ok && item.call.Name == "process" {
		changed := false
		for _, outcome := range outcomes {
			changed = x.recordProcessOutcome(outcome, evidence) || changed
		}
		return changed || len(receipts) > 0
	}
	checkRecorded := false
	if item.call.Name == "run_script" || item.call.Name == "shell" {
		header, _, _ := strings.Cut(strings.TrimPrefix(item.content, "error: "), "\n")
		if strings.HasPrefix(header, "exit=") {
			status := "failed"
			if item.ok && (header == "exit=0" || strings.HasPrefix(header, "exit=0,")) {
				status = "passed"
			}
			h.recordCheck(recoveryCheck{Operation: item.call.Name, Evidence: evidence, Status: status, Basis: "process_exit"})
			checkRecorded = true
		}
	}
	args, _ := json.Marshal(sanitizedToolArguments(item.call.Name, item.args))
	digest := recoveryFingerprint(string(args))
	operation := x.r.tools.LoopKey(item.call.Name, item.args)
	// File mutations and multi-purpose scripts require an exact match. Read
	// retries may change the requested amount while keeping the same start.
	switch item.call.Name {
	case "read_file":
		operation += fmt.Sprintf("/%v/%v/%v", item.args["offset"], item.args["line"], item.args["windows"])
	case "write_file", "edit_file", "shell", "run_script", "call_service":
		operation = string(args)
	}
	if operation == "" {
		operation = string(args)
	}
	key := recoveryFingerprint(item.call.Name + "\x00" + operation)
	for index := range h.Failures {
		failure := &h.Failures[index]
		if failure.Key != key || failure.Resolved != "" {
			continue
		}
		if item.ok {
			failure.Resolved, failure.Next = evidence, ""
		} else {
			failure.recordAttempt(evidence, digest)
		}
		return true
	}
	if !item.ok {
		failure := recoveryFailure{Run: x.runID, Operation: item.call.Name, Key: key}
		if checkRecorded {
			failure.Cause = "nonzero_exit"
		}
		failure.recordAttempt(evidence, digest)
		if len(h.Failures) == recoveryItems {
			h.Failures = h.Failures[1:]
		}
		h.Failures = append(h.Failures, failure)
		return true
	}
	return len(receipts) > 0 || checkRecorded && h.active()
}

func (x *runState) noteProjectVerification(outcome tools.CommandOutcome, evidence string) {
	if outcome.Verification != nil {
		proof := *outcome.Verification
		proof.Evidence, proof.Chat = evidence, x.s.ID
		x.s.NoteProjectVerification(proof)
	}
}

func (x *runState) tellProjectGuidance(outcome tools.CommandOutcome) {
	if outcome.Purpose == "inspection" || commandFailureSignature(outcome) == "" ||
		outcome.RetryTarget == "" || len(x.projectHints) >= 8 {
		return
	}
	key := outcome.RetryScope + "\x00" + outcome.RetryTarget
	if x.projectHints[key] {
		return
	}
	if x.projectHints == nil {
		x.projectHints = make(map[string]bool)
	}
	x.projectHints[key] = true
	note, evidence := x.r.tools.CommandProjectGuidance(x.s, outcome)
	if note == "" {
		return
	}
	if evidence != "" {
		note += " Evidence " + evidence + "."
	}
	x.r.appendHarnessLine(x.ctx, x.connection, x.s, x.runID, x.turn, note)
}

func (failure *recoveryFailure) recordAttempt(evidence, args string) {
	for _, attempt := range failure.Attempts {
		if attempt.Evidence == evidence {
			return
		}
	}
	changed := false
	if n := len(failure.Attempts); n > 0 {
		changed = failure.Attempts[n-1].Args != args
	}
	if len(failure.Attempts) == 4 {
		failure.Attempts = append(failure.Attempts[:1], failure.Attempts[2:]...)
	}
	failure.Attempts = append(failure.Attempts, recoveryAttempt{Evidence: evidence, Args: args, Changed: changed})
	failure.Count++
	failure.Next = "inspect_evidence"
	if failure.Count >= 2 && !changed {
		failure.Next = "change_approach_or_ask"
	}
}

func (x *runState) compactionFailure(stage string, err error, empty bool) *events.CompactionFailure {
	record := &events.CompactionFailure{Stage: stage, Reason: "unknown", Recovery: "continue_with_recorded_state"}
	var kind string
	if err != nil {
		record.Status, kind = serverRefusal(err)
	}
	switch {
	case empty:
		record.Reason = "empty_summary"
	case kind == "exceed_context_size_error" || kind == "context_length_exceeded" || tokenWindowRefusal(err):
		record.Reason = "context_rejected"
		record.Window, _ = windowLimitError(err)
		if record.Window > 0 {
			record.LimitEvidence = "provider_message"
		}
		record.Recovery = "reduce_request_or_change_model"
	case record.Status == 429 || record.Status >= 500 || llm.TransportKindOf(err) != "":
		record.Reason = "transient"
	}
	for _, result := range x.recovery.Results {
		record.References = append(record.References, result.Evidence)
	}
	for _, check := range x.recovery.Checks {
		record.References = append(record.References, check.Evidence)
	}
	for _, failure := range x.recovery.Failures {
		if failure.Resolved == "" && len(failure.Attempts) > 0 {
			record.References = append(record.References, failure.Attempts[len(failure.Attempts)-1].Evidence)
		}
	}
	return record
}
