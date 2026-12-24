package tools

import (
	"context"
	"encoding/json"
	"time"

	"harness/internal/cron"
	"harness/internal/session"
)

type ScheduleState struct{}

func (ScheduleState) Name() string { return "schedule_state" }
func (ScheduleState) Description() string {
	return "Read or stage this job's own JSON state. Report updates commit with a completed report; checkpoint updates commit when the run has nothing to report. Use nothing_to_report when this run found nothing worth telling the user; nothing is then delivered."
}

func (ScheduleState) Schema() map[string]any {
	return map[string]any{"type": "object", "properties": map[string]any{
		"action":         map[string]any{"type": "string", "enum": []string{"get", "history", "append", "update", "nothing_to_report"}, "description": "Use get for a key, history for recent changes, append for a stable item, update for a version-checked value, or nothing_to_report to end this run without a report."},
		"key":            map[string]any{"type": "string", "description": "A job-local key, optional for history."},
		"item_id":        map[string]any{"type": "string", "description": "Stable item ID for append, for example a used pattern key."},
		"value":          map[string]any{"description": "A JSON value of at most 2,048 bytes. The job keeps 32 keys and the last 32 changes, within 64 KiB."},
		"expect_version": map[string]any{"type": "integer", "description": "For update, the version returned by get, or 0 for a new key."},
		"limit":          map[string]any{"type": "integer", "description": "Newest entries for history, up to 16. Defaults to 8."},
		"checkpoint":     map[string]any{"type": "boolean", "description": "Select the separate staging view kept when the run has nothing to report."},
	}, "required": []string{"action"}}
}

func (tool ScheduleState) Call(ctx context.Context, item *session.Session, args map[string]any) (string, error) {
	detail := tool.CallDetailed(ctx, item, args)
	return detail.Content, detail.Err
}

func (ScheduleState) AvailableIn(ctx context.Context, item *session.Session) bool {
	state := cron.CurrentOccurrence(ctx)
	return item != nil && item.ParentSessionID == "" && state.Matches(item.ID, item.CreatedAt.UTC().Format(time.RFC3339Nano))
}

func (tool ScheduleState) CallDetailed(ctx context.Context, item *session.Session, args map[string]any) CallDetail {
	if !tool.AvailableIn(ctx, item) {
		return CallDetail{Err: failuref(FailureDenied, "schedule state is available only to its current owning run")}
	}
	if err := ctx.Err(); err != nil {
		return CallDetail{Err: err}
	}
	var operation cron.StateOperation
	for key, value := range args {
		switch key {
		case "action":
			operation.Action, _ = value.(string)
		case "key":
			operation.Key, _ = value.(string)
		case "item_id":
			operation.ItemID, _ = value.(string)
		case "checkpoint":
			operation.Checkpoint, _ = value.(bool)
		case "limit":
			operation.Limit = number(value, -1)
		case "value":
			data, err := json.Marshal(value)
			if err != nil {
				return CallDetail{Err: declareCause(err, FailureInvalidArgs)}
			}
			operation.Value = data
		case "expect_version":
			data, err := json.Marshal(value)
			var version uint64
			if err != nil || value == nil || json.Unmarshal(data, &version) != nil {
				return CallDetail{Err: failuref(FailureInvalidArgs, "expect_version must be a nonnegative whole number")}
			}
			operation.ExpectVersion = &version
		default:
			return CallDetail{Err: failuref(FailureInvalidArgs, "unknown schedule state argument %q", key)}
		}
	}
	reply, err := cron.CurrentOccurrence(ctx).Apply(operation)
	if err != nil {
		return CallDetail{Err: declareCause(err, FailureInvalidArgs)}
	}
	data, err := json.Marshal(reply)
	return CallDetail{Content: string(data), Err: err, Untrusted: true}
}
