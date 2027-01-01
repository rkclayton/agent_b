package phoneaccess

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"harness/internal/events"
	"harness/internal/projection"
)

func RunView(run projection.Run) (projection.Run, bool) {
	if !privateModelStop(run.LastStopReason) || run.LastStopDetail == "" {
		return run, false
	}
	run.LastStopDetail = ""
	return run, true
}

func privateModelStop(reason string) bool {
	switch reason {
	case "model_unreachable", "model_error", "model_stream_exhausted", "connection_not_runnable":
		return true
	}
	return false
}

func ModelAvailability(value projection.ModelAvailability, unavailable bool) (projection.ModelAvailability, bool) {
	safe := projection.ModelAvailability{Detail: "waiting for model"}
	if unavailable {
		safe.Detail = "model unreachable"
	} else {
		switch value.Detail {
		case "loading model", "connected; waiting for model response", "waiting for model · busy with another chat":
			safe.Detail = value.Detail
		}
	}
	return safe, safe != value
}

func StatusEvent(event events.Event) (events.Event, bool) {
	data, ok := event.Data.(map[string]any)
	if !ok {
		return event, false
	}
	switch event.Type {
	case events.ModelBusy, events.ModelUnreachable:
		detail, _ := data["detail"].(string)
		safe, _ := ModelAvailability(projection.ModelAvailability{Detail: detail}, event.Type == events.ModelUnreachable)
		event.Data = map[string]any{"detail": safe.Detail}
	case events.RunStopped:
		reason, _ := data["reason"].(string)
		if !privateModelStop(reason) {
			return event, false
		}
		clean := maps.Clone(data)
		delete(clean, "detail")
		event.Data = clean
	default:
		return event, false
	}
	event.Raw, event.Body = nil, nil
	return event, true
}

func StatusEntry(entry projection.ChatEntry) (projection.ChatEntry, bool) {
	if entry.Event == nil {
		return entry, false
	}
	safe, changed := StatusEvent(*entry.Event)
	if changed {
		entry.Event = &safe
		if data, ok := safe.Data.(map[string]any); safe.Type == events.RunStopped && ok && data["reason"] == "model_unreachable" {
			entry.Text = ""
		}
	}
	return entry, changed
}

func StatusSlice[T any](values []T, sanitize func(T) (T, bool)) ([]T, bool) {
	var result []T
	for i, value := range values {
		if safe, changed := sanitize(value); changed {
			if result == nil {
				result = slices.Clone(values)
			}
			result[i] = safe
		}
	}
	if result == nil {
		return values, false
	}
	return result, true
}

func StatusSnapshot(view projection.Snapshot) projection.Snapshot {
	if view.HistoryTotal == 0 && view.Chat == nil {
		view.Chat = []projection.ChatEntry{}
	}
	view.Run, _ = RunView(view.Run)
	if view.ModelBusy != nil {
		safe, _ := ModelAvailability(*view.ModelBusy, false)
		view.ModelBusy = &safe
	}
	if view.ModelUnreachable != nil {
		safe, _ := ModelAvailability(*view.ModelUnreachable, true)
		view.ModelUnreachable = &safe
	}
	view.Chat, _ = StatusSlice(view.Chat, StatusEntry)
	view.Timeline, _ = StatusSlice(view.Timeline, StatusEvent)
	return view
}

func StatusPatch(patch projection.Patch, permissions bool) projection.Patch {
	// Existing phone reducers reject unknown paths: /permissions goes only to a phone whose
	// chat.open accepts it (item 3bq).
	if !permissions && slices.ContainsFunc(patch.Operations, func(op projection.Operation) bool { return op.Path == "/permissions" }) {
		patch.Operations = slices.DeleteFunc(slices.Clone(patch.Operations), func(op projection.Operation) bool { return op.Path == "/permissions" })
	}
	copied := false
	for i, op := range patch.Operations {
		var safe json.RawMessage
		switch op.Path {
		case "/model_busy", "/model_unreachable":
			if string(op.Value) != "null" {
				safe = phoneStatusValue(op.Value, func(value projection.ModelAvailability) (projection.ModelAvailability, bool) {
					return ModelAvailability(value, op.Path == "/model_unreachable")
				})
			}
		case "/run":
			safe = phoneStatusValue(op.Value, RunView)
		case "/chat":
			if op.Op == "append" {
				safe = phoneStatusValue(op.Value, StatusEntry)
			} else if op.Op == "replace" {
				safe = phoneStatusValue(op.Value, func(values []projection.ChatEntry) ([]projection.ChatEntry, bool) {
					return StatusSlice(values, StatusEntry)
				})
			}
		case "/timeline":
			if op.Op == "append" {
				safe = phoneStatusValue(op.Value, StatusEvent)
			} else if op.Op == "replace" {
				safe = phoneStatusValue(op.Value, func(values []events.Event) ([]events.Event, bool) {
					return StatusSlice(values, StatusEvent)
				})
			}
		default:
			if op.Op == "upsert" && strings.HasPrefix(op.Path, "/chat/") {
				safe = phoneStatusValue(op.Value, StatusEntry)
			}
		}
		if safe != nil {
			if !copied {
				patch.Operations = slices.Clone(patch.Operations)
				copied = true
			}
			patch.Operations[i].Value = safe
		}
	}
	return patch
}

func phoneStatusValue[T any](raw json.RawMessage, sanitize func(T) (T, bool)) json.RawMessage {
	var value T
	if json.Unmarshal(raw, &value) == nil {
		if safe, changed := sanitize(value); changed {
			encoded, _ := json.Marshal(safe)
			return encoded
		}
	}
	return nil
}
