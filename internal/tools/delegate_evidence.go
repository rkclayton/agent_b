package tools

import (
	"fmt"
	"strings"

	"harness/internal/events"
)

// 2rt check 13: what a helper verified comes from its recorded tool calls,
// not from its narrative, and the outcome is the one after execution and
// write settlement.

const (
	DelegateDone      = "done"
	DelegateFailed    = "failed"
	DelegateCancelled = "cancelled"
	DelegateCollided  = "collided"
	delegateMaxChecks = 40
)

// DelegateCheck is one thing a helper looked at: the tool, its target (a
// path with the part read, a URL, a query or a service path) and whether
// the call succeeded.
type DelegateCheck struct {
	Tool   string `json:"tool"`
	Target string `json:"target"`
	OK     bool   `json:"ok"`
}

// DelegateChecks reads a helper transcript's tool calls and their results,
// at most forty, and counts the rest.
func DelegateChecks(transcript []events.Message) ([]DelegateCheck, int) {
	results := map[string]bool{}
	for _, message := range transcript {
		if message.Role == "tool" && message.ToolCallID != "" {
			results[message.ToolCallID] = message.OK == nil || *message.OK
		}
	}
	checks, more := []DelegateCheck{}, 0
	for _, message := range transcript {
		for _, call := range message.ToolCalls {
			ok, answered := results[call.ID]
			if !answered {
				continue
			}
			if len(checks) == delegateMaxChecks {
				more++
				continue
			}
			args, _ := DecodeArgs(call.Arguments)
			checks = append(checks, DelegateCheck{Tool: call.Name, Target: checkTarget(call.Name, args), OK: ok})
		}
	}
	return checks, more
}

func checkTarget(name string, args map[string]any) string {
	text := func(key string) string { value, _ := args[key].(string); return strings.TrimSpace(value) }
	number := func(key string) (int, bool) {
		value, ok := args[key].(float64)
		return int(value), ok
	}
	switch name {
	case "read_file":
		target := text("path")
		if line, ok := number("line"); ok {
			lines, given := number("lines")
			if !given {
				lines = 200
			}
			return fmt.Sprintf("%s lines %d-%d", target, line, line+lines-1)
		}
		if offset, ok := number("offset"); ok {
			limit, _ := number("limit")
			return fmt.Sprintf("%s bytes %d+%d", target, offset, limit)
		}
		if windows, ok := args["windows"].([]any); ok && len(windows) > 0 {
			return fmt.Sprintf("%s (%d windows)", target, len(windows))
		}
		return target
	case "fetch_url":
		if url := text("url"); url != "" {
			return url
		}
		if list, ok := args["urls"].([]any); ok {
			return fmt.Sprintf("%d addresses", len(list))
		}
	case "web_search":
		return text("query")
	case "call_service":
		return strings.TrimSpace(text("method") + " " + text("service") + " " + text("path"))
	case "list_dir", "write_file", "edit_file":
		return text("path")
	case "search":
		return strings.TrimSpace(text("pattern") + " " + text("path"))
	case "shell":
		command := text("command")
		if len(command) > 80 {
			command = command[:80] + "…"
		}
		return command
	}
	return ""
}

// Evidence is the parent's compact account of a helper: its outcome, what it
// checked and how, its reference, and then its own words.
func (r DelegateResult) Evidence() string {
	var out strings.Builder
	out.WriteString(DelegateHeader + "\n")
	outcome := r.Outcome
	if outcome == "" {
		outcome = DelegateDone
	}
	out.WriteString("outcome: " + outcome)
	if r.Reason != "" {
		out.WriteString(" — " + r.Reason)
	}
	out.WriteString("\n")
	if r.Ref != "" {
		out.WriteString("helper: " + r.Ref + "\n")
	}
	fmt.Fprintf(&out, "elapsed %.1f s, %d tool calls\n", float64(r.DurationMS)/1000, r.ToolCalls)
	if len(r.Checks) > 0 {
		parts := make([]string, 0, len(r.Checks))
		for _, check := range r.Checks {
			state := "ok"
			if !check.OK {
				state = "failed"
			}
			parts = append(parts, strings.TrimSpace(check.Tool+" "+check.Target)+" ("+state+")")
		}
		out.WriteString("checked: " + strings.Join(parts, "; "))
		if r.MoreChecks > 0 {
			fmt.Fprintf(&out, "; and %d more", r.MoreChecks)
		}
		out.WriteString("\n")
	} else {
		out.WriteString("checked: nothing through tools\n")
	}
	if len(r.Applied) > 0 {
		out.WriteString("applied whole: " + strings.Join(r.Applied, ", ") + "\n")
	}
	if len(r.Collided) > 0 {
		out.WriteString("not applied; collided: " + strings.Join(r.Collided, ", ") + "\nhelper versions: " + r.Scratch + "\n")
	}
	if len(r.Files) > 0 {
		// item 35c: where each file is now that the helper has ended
		if r.Kept != "" {
			out.WriteString("files, kept aside in " + r.Kept + ":\n")
		} else {
			out.WriteString("files:\n")
		}
		for _, file := range r.Files {
			if file.Removed {
				out.WriteString("- " + file.Path + " (removed)\n")
				continue
			}
			fmt.Fprintf(&out, "- %s (%d bytes)\n", file.Path, file.Bytes)
		}
	}
	if strings.TrimSpace(r.Summary) != "" {
		out.WriteString("helper's own words:\n" + r.Summary)
	}
	return strings.TrimRight(out.String(), "\n")
}
