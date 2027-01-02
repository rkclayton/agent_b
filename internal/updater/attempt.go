package updater

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"harness/internal/events"
	"harness/internal/failure"
)

// A fixed slot ring survives a failed setup, without rewriting older entries.
const pendingSlots = 64

const stallReasons = "auto_update_off user_postponed run_in_progress download_failed other"

var pendingMu sync.Mutex
var lastAttempt time.Time
var numericVersion = regexp.MustCompile("^v?[0-9]{1,6}[.][0-9]{1,6}[.][0-9]{1,6}$")

func resultVersion(s string) string {
	if numericVersion.MatchString(s) {
		return "v" + strings.TrimPrefix(s, "v")
	}
	return "unknown"
}
func fixed(s, options, fallback string) string {
	if slices.Contains(strings.Fields(options), s) {
		return s
	}
	return fallback
}
func pendingFile(dir string, i int) string { return filepath.Join(dir, fmt.Sprintf("%02d.json", i)) }
func pendingFailure(step string, err error) {
	log.Printf("operation=diagnostic_receipt step=%s reason=%s type=%T", step, failure.Code(err), err)
}

func savePending(root string, event map[string]any) {
	if root == "" {
		return
	}
	pendingMu.Lock()
	defer pendingMu.Unlock()
	dir := filepath.Join(root, "diagnostics", "pending")
	if err := os.MkdirAll(dir, 0700); err != nil {
		pendingFailure("directory", err)
		return
	}
	cursor := filepath.Join(dir, "next")
	index := 0
	if f, e := os.Open(cursor); e == nil {
		if _, err := fmt.Fscan(io.LimitReader(f, 3), &index); err != nil {
			pendingFailure("read_cursor", err)
		}
		f.Close()
	} else if !os.IsNotExist(e) {
		pendingFailure("open_cursor", e)
	}
	if index < 0 || index >= pendingSlots {
		index = 0
	}
	// Receipt keys must stay distinct even on a coarse system clock.
	now := time.Now().UTC()
	if !now.After(lastAttempt) {
		now = lastAttempt.Add(time.Nanosecond)
	}
	lastAttempt = now
	event["at"] = now.Format(time.RFC3339Nano)
	data, err := json.Marshal(event)
	if err != nil {
		pendingFailure("encode", err)
		return
	}
	if err = os.WriteFile(pendingFile(dir, index), data, 0600); err != nil {
		pendingFailure("write", err)
		return
	}
	if err = os.WriteFile(cursor, []byte(strconv.Itoa((index+1)%pendingSlots)), 0600); err != nil {
		pendingFailure("write_cursor", err)
	}
}

// InstallFailure keeps the installer's class independent of the local remedy.
type InstallFailure struct {
	Class, Message string
}

func (e *InstallFailure) Error() string { return e.Message }

// FailureClass names the kind of failure in fixed words and carries none of the text.
func FailureClass(detail string) string {
	detail = strings.ToLower(detail)
	for _, pair := range [][2]string{
		{"agent_b is still running (pid ", "locked"}, {"access is denied", "access"}, {"permission denied", "access"}, {"belongs to a different account", "access"}, {"used by another process", "locked"}, {"disk space", "disk_full"}, {"no space", "disk_full"}, {"timeout", "timeout"}, {"timed out", "timeout"}, {"within 300 seconds", "timeout"}, {"deadline exceeded", "timeout"}, {"signature", "signature"}, {"sha-256", "signature"}, {"certificate", "signature"}, {"port is already", "port_busy"}, {"only one usage of each socket address", "port_busy"}, {"address already in use", "port_busy"}, {"configuration error", "settings"}, {"not valid json", "settings"}, {"exit status", "process_exit"}, {"exited:", "process_exit"}, {"could not install the desktop package", "settings"}, {"dial tcp", "network"}, {"no such host", "network"}, {"connection refused", "network"},
	} {
		if strings.Contains(detail, pair[0]) {
			return pair[1]
		}
	}
	return "other"
}
func RecordAttempt(root, action, phase, from, to, outcome, detail string, started time.Time) {
	recordAttempt(root, action, phase, from, to, outcome, FailureClass(detail), started)
}

func recordAttempt(root, action, phase, from, to, outcome, class string, started time.Time) {
	stage := "verify"
	switch phase {
	case "download", "downloading":
		stage = "download"
	case "stop-old", "stopping the running application":
		stage = "stop-old"
	case "copy", "copying the application", "seeding the configuration":
		stage = "copy"
	case "register", "registering the application":
		stage = "register"
	case "start", "restarting", "finished":
		stage = "start"
	}
	failure := "none"
	outcome = fixed(outcome, "ok cancelled", "failed")
	if outcome == "failed" {
		failure = fixed(class, "access locked disk_full network timeout signature port_busy settings process_exit", "other")
	}
	savePending(root, map[string]any{"type": events.InstallResult, "action": fixed(action, "update uninstall", "install"), "stage": stage, "from": resultVersion(from), "to": resultVersion(to), "outcome": outcome, "failure_class": failure, "duration_ms": max(0, min(time.Since(started).Milliseconds(), 86400000))})
}
func RecordStall(root, from, to, reason string) {
	savePending(root, map[string]any{"type": events.UpdateStall, "from": resultVersion(from), "to": resultVersion(to), "reason": fixed(reason, stallReasons, "other")})
}

const setupFields = "temperature top_p top_k min_p seed max_tokens max_completion_tokens presence_penalty frequency_penalty repeat_penalty reasoning_effort stream_options tools tool_choice"

func SetupStep(step, kind, failure, field string) map[string]any {
	if fixed(step, "opened address_entered models_listed model_chosen test_sent test_answered connection_saved first_chat_sent", "") == "" {
		return nil
	}
	switch strings.ToLower(kind) {
	case "ollama":
		kind = "Ollama"
	case "vllm":
		kind = "vLLM"
	case "llama.cpp", "llamacpp":
		kind = "llama.cpp"
	case "openai", "openai-compatible":
		kind = "OpenAI-compatible"
	default:
		kind = "unknown"
	}
	failure = fixed(failure, "none unreachable tls auth http_4xx http_5xx timeout refused_params model_missing", "other")
	event := map[string]any{"type": "setup.step", "step": step, "server_kind": kind, "outcome": "failed"}
	if failure == "none" {
		event["outcome"] = "ok"
	}
	if failure == "refused_params" {
		if fixed(field, setupFields, "") != "" {
			event["field"] = field
		} else {
			failure = "other"
		}
	}
	event["failure_class"] = failure
	return event
}
func RecordSetup(root, step, kind, failure, field string) {
	if event := SetupStep(step, kind, failure, field); event != nil {
		savePending(root, event)
	}
}
func SetupFailure(detail string) (string, string) {
	text := strings.ToLower(detail)
	if strings.Contains(text, "refus") || strings.Contains(text, "reject") || strings.Contains(text, "unsupported") || strings.Contains(text, "not supported") || strings.Contains(text, "400") || strings.Contains(text, "422") {
		for _, field := range strings.Fields(setupFields) {
			if slices.Contains(strings.FieldsFunc(text, func(r rune) bool { return !(r == '_' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9') }), field) {
				return "refused_params", field
			}
		}
	}
	for _, pair := range [][2]string{{"timeout", "timeout"}, {"timed out", "timeout"}, {"deadline exceeded", "timeout"}, {"did not answer in", "timeout"}, {"tls", "tls"}, {"certificate", "tls"}, {"401", "auth"}, {"403", "auth"}, {"no model", "model_missing"}, {"model not found", "model_missing"}, {"not served", "model_missing"}, {"dial tcp", "unreachable"}, {"no such host", "unreachable"}, {"connection refused", "unreachable"}, {"http 4", "http_4xx"}, {"http 5", "http_5xx"}} {
		if strings.Contains(text, pair[0]) {
			return pair[1], ""
		}
	}
	return "other", ""
}

// ReplayAttempts projects only admitted install and update stall fields. Recheck
// every word read from disk. Never forward a local record wholesale.
func ReplayAttempts(root string, offer func(kind, at string, data map[string]any, ack func()) bool) bool {
	if root == "" {
		return false
	}
	dir := filepath.Join(root, "diagnostics", "pending")
	if _, err := os.Stat(dir); err != nil {
		return false
	}
	queued := false
	for i := range pendingSlots {
		path := pendingFile(dir, i)
		f, err := os.Open(path)
		if err != nil {
			if !os.IsNotExist(err) {
				pendingFailure("open", err)
			}
			continue
		}
		var row struct {
			Type, At, Action, Stage, Outcome, From, To, Reason string
			Failure                                            string `json:"failure_class"`
			Duration                                           int64  `json:"duration_ms"`
		}
		err = json.NewDecoder(io.LimitReader(f, 1024)).Decode(&row)
		f.Close()
		if err != nil {
			if err != io.EOF {
				pendingFailure("decode", err)
			}
			continue
		}
		at, err := time.Parse(time.RFC3339Nano, row.At)
		if err != nil || at.UTC().Format(time.RFC3339Nano) != row.At {
			continue
		}
		var kind string
		data := map[string]any{"from": resultVersion(row.From), "to": resultVersion(row.To)}
		switch row.Type {
		case events.UpdateStall:
			kind = row.Type
			data["reason"] = fixed(row.Reason, stallReasons, "other")
		case events.InstallResult:
			stage := fixed(row.Stage, "download verify stop-old copy register start", "")
			if stage == "" || (row.Action != "install" && row.Action != "update") || (row.Outcome != "ok" && row.Outcome != "failed") {
				continue
			}
			if row.Outcome == "failed" && fixed(row.Failure, "access locked disk_full network timeout signature port_busy settings process_exit other", "") != "" && row.Duration >= 0 && row.Duration <= 86400000 {
				kind = events.InstallResult
				data["action"], data["stage"], data["outcome"] = row.Action, stage, row.Outcome
				data["failure_class"], data["duration_ms"] = row.Failure, row.Duration
				break
			}
			kind = "install"
			data["step"], data["class"] = stage, row.Outcome
		default:
			continue
		}
		if offer(kind, row.At, data, func() {
			pendingMu.Lock()
			defer pendingMu.Unlock()
			f, err := os.Open(path)
			if err != nil {
				return
			}
			var current struct{ At string }
			err = json.NewDecoder(io.LimitReader(f, 1024)).Decode(&current)
			f.Close()
			if err == nil && current.At == row.At {
				// A scanner may still hold a read handle without delete sharing.
				if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
					if err := os.Truncate(path, 0); err != nil {
						pendingFailure("ack", err)
					}
				}
			}
		}) {
			queued = true
		}
	}
	return queued
}
