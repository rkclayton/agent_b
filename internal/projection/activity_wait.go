package projection

import "harness/internal/events"

type ActivityWait struct {
	Kind    string `json:"kind"`
	SinceMS int64  `json:"since_ms"`
	Attempt int    `json:"attempt,omitempty"`
	Of      int    `json:"of,omitempty"`
}

// Waits advance on run events. Repeated status polling keeps the original time.
func projectActivityWait(next Snapshot, event events.Event, data map[string]any) Snapshot {
	if event.Type == events.RunStopped && event.RunID == next.Run.LastRunID {
		next.Activity.Wait = nil
		return next
	}
	if event.RunID == "" || event.RunID != next.Run.RunID {
		return next
	}
	var wait ActivityWait
	switch event.Type {
	case events.RunQueued:
		wait.Kind = "model_queued"
	case events.RunStarted:
		if next.Activity.Stage == "" || next.Activity.Stage == "wait_user" {
			next.Activity.Stage, next.Activity.StageState = "assemble", "enter"
		}
	case events.RunResumed, events.RunStopping, events.ApprovalRequired, events.ModelResponse, events.ToolCallEvent:
		// The run state or the active stage describes the action now.
	case events.Stage:
		stage, state := stringValue(data["stage"]), stringValue(data["state"])
		switch {
		case stage == "compact" && state == "enter":
			wait.Kind = "compacting"
		case stage == "call_model" && state == "enter",
			stage == "assemble" && state == "exit":
			return next
		}
	case events.ModelRequest:
		wait.Kind = "model_waiting"
	case events.ModelBusy:
		if next.Run.Status != "running" || next.Activity.Stage != "call_model" ||
			next.Activity.StageState != "enter" || next.Activity.Stream != nil && next.Activity.Stream.HasChunk && !next.Activity.Stream.Done {
			return next
		}
		switch stringValue(data["kind"]) {
		case "loading":
			wait.Kind = "model_loading"
		case "waiting":
			wait.Kind = "model_waiting"
		case "queued":
			wait.Kind = "model_queued"
		case "": // Older journals carried only the display line.
			switch stringValue(data["detail"]) {
			case "loading model":
				wait.Kind = "model_loading"
			case "connected; waiting for model response":
				wait.Kind = "model_waiting"
			case "waiting for model · busy with another chat":
				wait.Kind = "model_queued"
			default:
				return next
			}
		default:
			return next
		}
	case events.ModelRetry:
		attempt, of := intValue(data["attempt"]), intValue(data["max_attempts"])
		if stringValue(data["reason"]) != "model_connection" || attempt < 1 || attempt > of {
			return next
		}
		wait.Kind, wait.Attempt, wait.Of = "model_retry", attempt, of
	case events.ModelDelta:
		switch stringValue(data["kind"]) {
		case "reasoning":
			if stream := next.Activity.Stream; stream != nil && stream.TotalChars > stream.ReasoningChars {
				return next
			}
			wait.Kind = "model_thinking"
		case "content", "tool_call":
		default:
			return next
		}
	default:
		return next
	}
	if wait.Kind == "" {
		next.Activity.Wait = nil
		return next
	}
	if current := next.Activity.Wait; current != nil &&
		current.Kind == wait.Kind && current.Attempt == wait.Attempt && current.Of == wait.Of {
		return next
	}
	wait.SinceMS = eventMillis(event)
	next.Activity.Wait = &wait
	return next
}
