package projection

import (
	"slices"
	"strconv"
	"strings"

	contextmgr "harness/internal/context"
	"harness/internal/events"
	"harness/internal/frame"
)

func prepareProjection(previous Snapshot, record Record) (Snapshot, map[string]any) {
	next := previous
	next.SchemaVersion = SchemaVersion
	next.Cursor = record.Cursor
	if next.ID == "" {
		next.ID = record.Event.SessionID
		next.Label = record.Event.SessionID
	}
	data := eventMap(record.Event.Data)
	if value := data["_retained"]; value != nil {
		var kept struct {
			Chat    ChatEntry        `json:"chat"`
			Stream  *StreamTelemetry `json:"stream"`
			Partial string           `json:"partial"`
		}
		if decode(value, &kept) == nil {
			next.Activity.Stream, next.Run.Partial = kept.Stream, kept.Partial
			if kept.Chat.Key != "" && chatTurn(next.Chat, kept.Chat.RunID, kept.Chat.Turn) != nil {
				next.Chat = next.mutableChat()
				*chatTurn(next.Chat, kept.Chat.RunID, kept.Chat.Turn) = kept.Chat
			}
		}
	}
	return next, data
}

func finishProjection(next Snapshot, record Record, data map[string]any, live bool) Snapshot {
	if next.workClock && next.Run.Status == "paused" && next.waitStartedAt == 0 && next.Activity.StartedAt != 0 {
		next.waitStartedAt = eventMillis(record.Event)
		next.Activity.WorkedMS = max(0, next.waitStartedAt-next.Activity.StartedAt-next.waitedMS)
	}
	if next.Run.Status != "paused" {
		if next.waitStartedAt != 0 {
			next.waitedMS += max(0, eventMillis(record.Event)-next.waitStartedAt)
			next.Activity.WaitedMS = next.waitedMS
			next.waitStartedAt, next.Activity.WorkedMS = 0, 0
		}
		next.Run.PausedFor = ""
	}
	appendNotice := chatNotice(record.Event.Type) || (record.Event.Type == events.CycleDetected && stringValue(data["stage"]) == "steer")
	if record.Event.Type == events.ProjectInstructions {
		files := stringSlice(data["files"])
		appendNotice = len(files) != 0
		// A window refresh can reread the same files. Retain both timeline events.
		if n := len(next.Chat); n > 0 {
			prior := next.Chat[n-1].Event
			if prior != nil && prior.Type == events.ProjectInstructions && slices.Equal(files, stringSlice(eventMap(prior.Data)["files"])) {
				appendNotice = false
			}
		}
	}
	if record.Event.Type == events.ModelRetry && stringValue(data["reason"]) == "model_connection" {
		appendNotice = false
	}
	if appendNotice && record.Event.Type == events.Compaction && stringValue(data["trigger"]) == "byte_limit_trim" {
		appendNotice = intValue(data["trimmed_results"]) > 0
	}
	if appendNotice {
		event := stripDiagnostic(record.Event)
		if event.Type == events.Compaction {
			if len(next.Timeline) > 0 {
				prior := next.Timeline[len(next.Timeline)-1]
				if prior.Type == events.CompactionSummary && prior.RunID == event.RunID {
					if retained := eventMap(prior.Data)["retained_results"]; retained != nil {
						data["retained_results"] = retained
					}
				}
			}
			if data["retained_results"] != nil {
				event.Data = data
			}
		}
		role := ""
		if value := stringValue(data["role"]); value == "c" || value == "aux" {
			role = "c"
		}
		entry := ChatEntry{Type: "notice", Key: "event:" + strconv.FormatInt(record.Event.Seq, 10), RunID: record.Event.RunID, Event: &event, AgentRole: role}
		if record.Event.Type == events.RunStopped && stringValue(data["reason"]) == "model_unreachable" && next.ModelUnreachable != nil {
			entry.Text = next.ModelUnreachable.Host
			next.Chat = upsertModelUnreachableNotice(next.Chat, entry)
		} else {
			next.Chat = next.appendChat(entry)
		}
	}
	if record.Event.Type == events.RunStopped {
		next.Chat = next.mutableChat()
		for index := range next.Chat {
			if next.Chat[index].Type == "agent" && next.Chat[index].RunID == record.Event.RunID {
				next.Chat[index].Done = true
			}
		}
	}
	// Timeline is an unbounded durable operational view. Streaming fragments are
	// retained only while their turn is live; completed response content lives in
	// messages/model.response and cannot evict operational history.
	retainTimeline := record.Event.Type != events.ToolProgress && !(record.Event.Type == events.DelegatedUsage && boolValue(data["live"]))
	if retainTimeline {
		if live {
			next.Timeline = append(next.Timeline, stripDiagnostic(record.Event))
		} else {
			next.Timeline = append(append([]events.Event(nil), next.Timeline...), stripDiagnostic(record.Event))
		}
	}
	if record.Event.Type == events.ModelResponse {
		next.Timeline = discardStream(next.Timeline, record.Event.RunID, intValue(data["turn"]), next.replaying)
	} else if record.Event.Type == events.RunStopped {
		next.Timeline = discardRunStream(next.Timeline, record.Event.RunID, next.replaying)
	}
	next.Cursor = record.Cursor
	return next
}

func projectSessionRenamed(next Snapshot, data map[string]any) Snapshot {
	by := stringValue(data["by"])
	if (by == "c" || by == "aux") && next.NamePinned {
		return next
	}
	provisional, known := data["provisional"].(bool)
	if !known {
		// Older journals use the same author for the immediate name and the later model name.
		provisional = by == "c" && strings.TrimSpace(next.Label) == ""
	}
	next.NameProvisional = provisional
	next.Label = stringValue(data["label"])
	if by == "user" {
		next.NamePinned = true
	}
	return next
}

func projectMemoryCleared(next Snapshot, data map[string]any) Snapshot {
	if strings.EqualFold(filepathClean(stringValue(data["dir"])), filepathClean(next.WorkspaceDir)) {
		next.MemoryContent = ""
	}
	return next
}

func projectSessionClosed(next Snapshot) Snapshot {
	next.Closed = true
	return next
}

func projectSessionReopened(next Snapshot) Snapshot {
	next.Closed = false
	next.RunAsYou = false
	return next
}

func projectRunQueued(next Snapshot, record Record, data map[string]any) Snapshot {
	next.Activity.StateStartedAt = eventMillis(record.Event)
	next.Run.Status = "queued"
	next.Run.RunID = firstString(data["run_id"], record.Event.RunID)
	next.Run.QueuePosition = intValue(data["position"])
	next.Run.WaitingBehind = stringValue(data["behind"])
	next.Run.WaitingBehindSessionID = stringValue(data["behind_session_id"])
	return next
}

func projectRunResumed(next Snapshot, record Record) Snapshot {
	next.Activity.StateStartedAt = eventMillis(record.Event)
	// an answered run took back the model slot it released on its
	// card; unlike run.started nothing about the run resets.
	next.Run.Status = "running"
	next.Run.QueuePosition = 0
	next.Run.WaitingBehind = ""
	next.Run.WaitingBehindSessionID = ""
	return next
}

func projectRunStopping(next Snapshot, record Record) Snapshot {
	next.Activity.StateStartedAt = eventMillis(record.Event)
	next.Run.Status = "stopping"
	return next
}

func projectRunLabeled(next Snapshot, record Record, data map[string]any) Snapshot {
	if record.Event.RunID == next.Run.LastRunID {
		next.Run.ResultLabel = stringValue(data["label"])
	}
	return next
}

func projectModelUnreachable(next Snapshot, data map[string]any) Snapshot {
	next.ModelUnreachable = &ModelAvailability{ConnectionID: connectionField(data, "connection_id"), Host: stringValue(data["host"]), Detail: stringValue(data["detail"])}
	next.ModelBusy = nil
	return next
}

func projectModelBusy(next Snapshot, data map[string]any) Snapshot {
	next.ModelBusy = &ModelAvailability{Kind: stringValue(data["kind"]), Host: stringValue(data["host"]), Detail: stringValue(data["detail"]), ServerKind: stringValue(data["server_kind"]),
		Signal: stringValue(data["signal"]), State: stringValue(data["state"]), HeardAt: stringValue(data["heard_at"])}
	return next
}

func differentFailedConnection(next Snapshot, connection string) bool {
	if next.ModelUnreachable == nil || connection == "" {
		return false
	}
	failed := firstString(next.ModelUnreachable.ConnectionID, next.ConnectionID)
	return failed != "" && failed != connection
}

// Resolve the old notice without claiming a probe succeeded on either model.
func resolveChangedModel(next Snapshot, data map[string]any) Snapshot {
	if differentFailedConnection(next, connectionField(data, "connection_id")) {
		return projectModelReachable(next)
	}
	return next
}

func projectModelReachable(next Snapshot) Snapshot {
	if next.ModelUnreachable != nil {
		next.Chat = resolveModelUnreachableNotice(next.Chat, next.ModelUnreachable.Host)
	}
	next.ModelUnreachable = nil
	next.ModelBusy = nil
	return next
}

func projectShellGrant(next Snapshot, data map[string]any) Snapshot {
	return projectOperatorGrant(next, data, true)
}

func projectFileGrant(next Snapshot, data map[string]any) Snapshot {
	return projectOperatorGrant(next, data, true)
}

func projectShellGrantLapsed(next Snapshot, data map[string]any) Snapshot {
	// item 34w: Revoke turns the command confirmation back on for the chat.
	if stringValue(data["rule"]) == "untrusted_confirmation" {
		next.UntrustedConfirmOff = false
		return next
	}
	return projectOperatorGrant(next, data, false)
}

func projectFileGrantLapsed(next Snapshot, data map[string]any) Snapshot {
	return projectOperatorGrant(next, data, false)
}

func projectOperatorGrant(next Snapshot, data map[string]any, granted bool) Snapshot {
	if stringValue(data["scope"]) == "session" && stringValue(data["identity"]) == "operator" {
		next.RunAsYou = granted
	}
	return next
}

func projectDelegatedUsage(next Snapshot, data map[string]any) Snapshot {
	if status := stringValue(data["status"]); status != "" {
		next.Activity.Delegate = &DelegateActivity{ID: stringValue(data["child_id"]), Status: status, ToolCalls: intValue(data["tool_calls"]), Stage: stringValue(data["stage"]), Tool: stringValue(data["tool"]), Target: stringValue(data["target"]), Turn: intValue(data["turn"])}
	} else if next.Activity.Delegate != nil {
		calls, _ := data["tool_calls"].([]any)
		next.Activity.Delegate = &DelegateActivity{ID: next.Activity.Delegate.ID, Status: next.Activity.Delegate.Status, ToolCalls: next.Activity.Delegate.ToolCalls + len(calls)}
	}
	return next
}

const helperActivityLimit = 8

// projectHelpers keeps one entry per running helper (item 357). A helper's time counts from its
// own first event and is never reset by another's; its speed is the last one it reported.
func projectHelpers(next Snapshot, record Record, data map[string]any) Snapshot {
	id, status := stringValue(data["child_id"]), stringValue(data["status"])
	if id == "" || status == "" {
		return next
	}
	helpers := append([]DelegateActivity(nil), next.Activity.Helpers...)
	at := -1
	for index := range helpers {
		if helpers[index].ID == id {
			at = index
			break
		}
	}
	if status != "running" {
		if at >= 0 {
			helpers = append(helpers[:at], helpers[at+1:]...)
		}
		next.Activity.Helpers = helpers
		return next
	}
	if at < 0 {
		if len(helpers) >= helperActivityLimit {
			return next
		}
		helpers = append(helpers, DelegateActivity{ID: id, Status: status, StartedAt: eventMillis(record.Event)})
		at = len(helpers) - 1
	}
	helper := &helpers[at]
	if ref := stringValue(data["ref"]); ref != "" {
		helper.Ref = ref
	}
	if task := stringValue(data["task"]); task != "" {
		helper.Task = task
	}
	if stage, tool := stringValue(data["stage"]), stringValue(data["tool"]); stage != "" || tool != "" {
		helper.Stage, helper.Tool, helper.Target = stage, tool, stringValue(data["target"])
	}
	if turn := intValue(data["turn"]); turn > 0 {
		helper.Turn = turn
	}
	if rate := intValue(data["rate"]); rate > 0 {
		helper.Rate = rate
	}
	next.Activity.Helpers = helpers
	return next
}

func projectModelRequest(next Snapshot, record Record, data map[string]any) Snapshot {
	at := eventMillis(record.Event)
	next.Activity.Stream = &StreamTelemetry{Key: turnKey(record.Event, data), StartedAt: at, LastChunkAt: at}
	next.Chat = next.appendChat(ChatEntry{Type: "agent", Key: "turn:" + turnKey(record.Event, data), RunID: record.Event.RunID, Turn: intValue(data["turn"]), AgentRole: "b"})
	return next
}

func projectModelProgress(next Snapshot, record Record, data map[string]any) Snapshot {
	next.Activity.Progress = cloneMap(data)
	next.Activity.Stream = touchStream(next.Activity.Stream, record.Event, data, false)
	return next
}

func projectModelConnectionRetry(next Snapshot, record Record, data map[string]any) Snapshot {
	next.Run.Partial = ""
	next.Activity.Progress = nil
	next.Activity.Stream = nil
	if boolValue(data["partial"]) {
		var entry *ChatEntry
		next.Chat, entry = chatWithMutableTurn(next.Chat, record.Event.RunID, intValue(data["turn"]))
		if entry != nil {
			*entry = ChatEntry{Type: "agent", Key: entry.Key, RunID: entry.RunID, Turn: entry.Turn, AgentRole: entry.AgentRole}
		}
	}
	return next
}

func projectToolCallEvent(next Snapshot, record Record, data map[string]any) Snapshot {
	next.Activity.StateStartedAt = eventMillis(record.Event)
	next.Activity.ActiveTool = stringValue(data["name"])
	args := mapValue(data["args"])
	entry := ChatEntry{Type: "tool", Key: "tool:" + stringValue(data["call_id"]), RunID: record.Event.RunID, CallID: stringValue(data["call_id"]), Name: stringValue(data["name"]), Args: &args}
	if value, measured := data["argument_ms"]; measured {
		ms := max(0, intValue(value))
		entry.ArgumentMS = &ms
	}
	next.Chat = next.appendChat(entry)
	return next
}

func projectToolToggled(next Snapshot, data map[string]any) Snapshot {
	next.Tools = cloneTools(next.Tools)
	for index := range next.Tools {
		if next.Tools[index].Name == stringValue(data["name"]) {
			next.Tools[index].Enabled = boolValue(data["enabled"])
			break
		}
	}
	return next
}

func projectApprovalRequired(next Snapshot, record Record) Snapshot {
	next.Activity.StateStartedAt = eventMillis(record.Event)
	next.Run.Status = "paused"
	next.Run.PausedFor = "approval"
	switch stringValue(eventMap(record.Event.Data)["kind"]) {
	case "question", "photo", "network":
		next.Run.PausedFor = "answer"
	case "credential":
		next.Run.PausedFor = "credential"
	}
	event := stripDiagnostic(record.Event)
	next.PendingApproval = &ChatEntry{Type: "notice", Key: "event:" + strconv.FormatInt(record.Event.Seq, 10), RunID: record.Event.RunID, Event: &event}
	return next
}

// A steer (item 2wg) is told to the model and shown in the chat; only the
// cycle decision raises the alarm.
func projectCycleDetected(next Snapshot, data map[string]any) Snapshot {
	if stringValue(data["stage"]) != "steer" {
		next.Activity.DispatchAlarm = true
	}
	return next
}

func projectWorkspaceConflict(next Snapshot) Snapshot {
	next.Activity.AlarmTool = next.Activity.ActiveTool
	return next
}

func projectCompactionSummary(next, previous Snapshot, record Record) (Snapshot, error) {
	var attempt events.CompactionSummaryData
	if err := decode(record.Event.Data, &attempt); err != nil {
		return previous, err
	}
	if attempt.Dispatched {
		next.CompactionModelCalls++
		next.CompactionPrompt += attempt.Usage.PromptTokens
		next.CompactionCompletion += attempt.Usage.CompletionTokens
	}
	return next, nil
}

func projectMemoryNoted(next Snapshot, data map[string]any) Snapshot {
	if stringValue(data["target"]) == "agent" {
		next.AgentMemoryPath = firstString(data["path"], next.AgentMemoryPath)
		next.AgentMemoryContent = strings.TrimRight(next.AgentMemoryContent, "\r\n") + "\n- " + stringValue(data["note"]) + "\n"
	} else {
		next.MemoryPath = firstString(data["path"], next.MemoryPath)
		next.MemoryContent = strings.TrimRight(next.MemoryContent, "\r\n") + "\n- " + stringValue(data["note"]) + "\n"
	}
	return next
}

func projectSessionCreated(next, previous Snapshot, record Record) (Snapshot, error) {
	var wrapper struct {
		Session        seed           `json:"session"`
		Chat           []ChatEntry    `json:"chat"`
		ToolWorkspaces map[int]string `json:"tool_workspaces"`
	}
	if err := decode(record.Event.Data, &wrapper); err != nil {
		return previous, err
	}
	next = wrapper.Session.snapshot(record.Cursor)
	next.replaying = previous.replaying
	if record.Event.SessionID != "" {
		next.ID = record.Event.SessionID
	}
	// a retained chat restored at startup is announced again with
	// its original created_at. It keeps the transcript already projected
	// from its earlier segments; reseeding it empty made a chat with twenty
	// messages of model context look like a new one.
	if len(wrapper.Chat) > 0 {
		next.Chat = wrapper.Chat
		for i := 0; i < min(len(previous.Chat), len(next.Chat)); i++ {
			if item := previous.Chat[i]; item.Key == next.Chat[i].Key && item.RunID == next.Chat[i].RunID {
				next.Chat[i].ToolWorkspace = item.ToolWorkspace
			}
		}
		applyToolWorkspaces(next.Chat, wrapper.ToolWorkspaces)
	} else if previous.ID == next.ID && previous.CreatedAt != "" && previous.CreatedAt == next.CreatedAt {
		next.Chat, next.Timeline = previous.Chat, previous.Timeline
	}
	if previous.ID == next.ID && previous.CreatedAt != "" && previous.CreatedAt == next.CreatedAt {
		next.AgentJob, next.firstUserSeen = previous.AgentJob, previous.firstUserSeen
		next.NameProvisional, next.TitleRetry = previous.NameProvisional, previous.TitleRetry
	}
	if previous.ID == next.ID {
		next.ExternalContentSeen = next.ExternalContentSeen || previous.ExternalContentSeen
		next.UntrustedConfirmOff = next.UntrustedConfirmOff || previous.UntrustedConfirmOff
		if next.OutsideSource == "" {
			next.OutsideSource = previous.OutsideSource
		}
	}
	if !next.ExternalContentSeen {
		for _, entry := range next.Chat {
			if events.OutsideAttachment(entry.Attachments) != "" || exposedToolResult(entry.Result) {
				next.ExternalContentSeen = true
				break
			}
		}
	}
	if !next.firstUserSeen {
		for _, entry := range next.Chat {
			if entry.Type == "user" {
				next.firstUserSeen = true
				next.AgentJob = entry.AgentMail.Job()
				break
			}
		}
		if !next.firstUserSeen {
			for _, msg := range next.Messages {
				if msg.Role == "user" {
					next.firstUserSeen = true
					next.AgentJob = msg.AgentMail.Job()
					break
				}
			}
		}
	}
	next.taskCard = currentTaskCard(next.Chat)
	if next.taskCard > 0 {
		next.taskCallID = next.Chat[next.taskCard-1].CallID
	}
	next.recoverLastSaid()
	return next, nil
}

func projectSessionUpdated(next Snapshot, record Record, data map[string]any) Snapshot {
	previousRoute := projectedChatRoute(next)
	next = resolveChangedModel(next, data)
	if mode := stringValue(data["permissions"]); mode == "ask" || mode == "skip" || mode == "contained" {
		next.Permissions = mode
	}
	if value, ok := data["tools"]; ok {
		var tools []Tool
		if decode(value, &tools) == nil {
			next.Tools = tools
		}
	}
	if created, ok := data["created_at"].(string); ok && created != "" {
		next.CreatedAt = created
	}
	if scratch, ok := data["scratch"].(bool); ok {
		next.Scratch = scratch
	}
	if _, ok := data["model_override"]; ok {
		next.ModelOverride = boolValue(data["model_override"])
	}
	if _, ok := data["pending_model"]; ok {
		next.PendingModel = stringValue(data["pending_model"])
	}
	if value, ok := data["thinking"]; ok {
		next.Thinking = stringValue(value)
	}
	if value := stringValue(data["workspace"]); value != "" {
		next.Workspace, next.WorkspaceDir, next.WorkspaceMissing = value, value, false
	}
	if stringValue(data["agent_id"]) != "" {
		next.OwnerID = stringValue(data["owner_id"])
	}
	next.AgentID = firstString(stringValue(data["agent_id"]), next.AgentID)
	next.ConnectionID = firstString(connectionField(data, "connection_id"), next.ConnectionID)
	if role := stringValue(data["role"]); role == "c" || role == "d" {
		next.ReadOnlyHistory = true
	}
	if next.ReadOnlyHistory {
		next.Role = "b"
	}
	if value := stringValue(data["agent_name"]); value != "" {
		next.AgentName = value
	}
	if value := connectionField(data, "b_connection"); value != "" {
		next.BConnection = value
	}
	if _, ok := data["runnable"]; ok {
		next.Runnable = boolValue(data["runnable"])
	}
	if _, ok := data["not_runnable_reason"]; ok {
		next.NotRunnableReason = stringValue(data["not_runnable_reason"])
	}
	if next.ReadOnlyHistory {
		next.Runnable, next.NotRunnableReason = false, "Read-only history"
	}
	if !next.Runnable && strings.TrimSpace(next.NotRunnableReason) == "" {
		next.NotRunnableReason = "chat is not runnable"
	}
	if _, ok := data["project_roots"]; ok {
		next.ProjectRoots = stringSlice(data["project_roots"])
	}
	if value, ok := data["project_content"]; ok {
		next.ProjectContent = stringValue(value)
	}
	if value, ok := data["project_files"]; ok {
		next.ProjectFiles = stringSlice(value)
	}
	if value, ok := data["project_notes"]; ok {
		next.ProjectNotes = stringSlice(value)
	}
	if _, ok := data["memory_path"]; ok {
		next.MemoryPath = stringValue(data["memory_path"])
	}
	if _, ok := data["memory_content"]; ok {
		next.MemoryContent = stringValue(data["memory_content"])
	}
	if value, ok := data["agent_memory_path"]; ok {
		next.AgentMemoryPath = stringValue(value)
	}
	if value, ok := data["agent_memory_content"]; ok {
		next.AgentMemoryContent = stringValue(value)
	}
	if value := stringValue(data["owner"]); value != "" {
		next.Owner = value
	}
	if notice := stringValue(data["notice"]); notice != "" {
		key := "event:"
		switch stringValue(data["notice_kind"]) {
		case "agent_deleted":
			key = "agent-deleted:"
		case "agent_network":
			key = "agent-network:"
		case "switched":
			key = "switched:"
			var change events.ChatRouteChange
			if data["route_change"] != nil && decode(data["route_change"], &change) == nil {
				return projectChatRouteChange(next, key+strconv.FormatInt(record.Event.Seq, 10), change)
			}
			if after := projectedChatRoute(next); previousRoute.AgentID != "" && previousRoute.ConnectionID != "" &&
				(previousRoute.AgentID != after.AgentID || previousRoute.ConnectionID != after.ConnectionID) {
				if names, modelOnly := strings.CutPrefix(notice, "Model · "); modelOnly {
					if from, to, found := strings.Cut(names, " → "); found {
						previousRoute.Model, after.Model = from, to
					}
				}
				return projectChatRouteChange(next, key+strconv.FormatInt(record.Event.Seq, 10), events.ChatRouteChange{Before: previousRoute, After: after})
			}
		}
		next.Chat = next.appendChat(ChatEntry{Type: "notice", Key: key + strconv.FormatInt(record.Event.Seq, 10), Text: notice})
	}
	if boolValue(data["initial_agent_pending"]) {
		next.InitialAgentPending = true
	}
	return next
}

func projectedChatRoute(chat Snapshot) events.ChatRoute {
	return events.ChatRoute{AgentID: chat.AgentID, AgentName: chat.AgentName, ConnectionID: chat.ConnectionID,
		ConnectionLabel: chat.BConnection, Model: chat.BConnection}
}

// A notice describes the route across the whole gap between chat messages.
// The individual selections remain in the session.updated events.
func projectChatRouteChange(next Snapshot, key string, change events.ChatRouteChange) Snapshot {
	priorIndex := -1
	for index := len(next.Chat) - 1; index >= 0; index-- {
		entry := next.Chat[index]
		if entry.Type == "user" || entry.Type == "agent" {
			break
		}
		if entry.routeChange != nil {
			priorIndex = index
			key = entry.Key
			change.Before = entry.routeChange.Before
			break
		}
	}
	var parts []string
	if change.Before.AgentID != change.After.AgentID {
		parts = append(parts, "Agent · "+change.Before.AgentName+" → "+change.After.AgentName)
	}
	if change.Before.ConnectionID != change.After.ConnectionID {
		before, after := change.Before.Model, change.After.Model
		if before == after {
			before, after = change.Before.ConnectionLabel, change.After.ConnectionLabel
		}
		parts = append(parts, "Model · "+before+" → "+after)
	}
	if priorIndex < 0 {
		if len(parts) > 0 {
			next.Chat = next.appendChat(ChatEntry{Type: "notice", Key: key, Text: strings.Join(parts, " · "), routeChange: &change})
		}
		return next
	}
	next.Chat = next.mutableChat()
	if len(parts) == 0 {
		next.Chat = slices.Delete(next.Chat, priorIndex, priorIndex+1)
	} else {
		next.Chat[priorIndex].Text = strings.Join(parts, " · ")
		next.Chat[priorIndex].routeChange = &change
	}
	return next
}

func projectProjectInstructions(next Snapshot, data map[string]any) Snapshot {
	if boolValue(data["lazy"]) {
		if block := stringValue(data["block"]); block != "" {
			if next.ProjectContent != "" {
				next.ProjectContent += "\n\n"
			}
			next.ProjectContent += block
		}
		next.ProjectFiles = appendUniqueStrings(next.ProjectFiles, stringSlice(data["files"])...)
		next.ProjectNotes = append(next.ProjectNotes, stringSlice(data["notes"])...)
		next.ProjectRoots = appendUniqueStrings(next.ProjectRoots, stringSlice(data["roots"])...)
	}
	return next
}

func projectWorkspaceBound(next Snapshot, data map[string]any) Snapshot {
	next.Workspace = stringValue(data["workspace_dir"])
	next.WorkspaceDir = next.Workspace
	next.WorkspaceMissing = boolValue(data["workspace_missing"])
	if _, ok := data["scratch"]; ok {
		next.Scratch = boolValue(data["scratch"])
		next.ProjectRoots = stringSlice(data["project_roots"])
	}
	next.ProjectContent = stringValue(data["project_content"])
	next.ProjectFiles = stringSlice(data["project_files"])
	next.ProjectNotes = stringSlice(data["project_notes"])
	next.MemoryPath = stringValue(data["memory_path"])
	next.MemoryContent = stringValue(data["memory_content"])
	if data["tools"] != nil {
		_ = decode(data["tools"], &next.Tools)
	}
	return next
}

func projectSessionReset(next Snapshot, data map[string]any) Snapshot {
	next.ExternalContentSeen = false
	next.InitialAgentPending = false
	next.OutsideSource, next.UntrustedConfirmOff = "", false
	next.Messages = []events.Message{}
	next.Tools = cloneTools(next.Tools)
	for index := range next.Tools {
		next.Tools[index].Calls = 0
	}
	next.QueuedMessages = 0
	next.QueuedMessageIDs = nil
	next.ModelTurns = 0
	next.CompactionCount = 0
	next.CompactionTokenDelta = 0
	next.CompactionModelCalls = 0
	next.CompactionPrompt = 0
	next.CompactionCompletion = 0
	next.Run = Run{Status: "idle"}
	next.Activity = Activity{CompletedStages: []string{}}
	next.Timeline = []events.Event{}
	next.Chat = []ChatEntry{}
	next.PendingApproval = nil
	if value := stringValue(data["log_path"]); value != "" {
		next.LogPath = value
	}
	return next
}

func projectRunStarted(next Snapshot, record Record, data map[string]any) Snapshot {
	next = resolveChangedModel(next, data)
	next.workClock = boolValue(data["work_clock"])
	next.waitedMS, next.waitStartedAt, next.Activity.WorkedMS = 0, 0, 0
	next.Activity.WaitedMS = 0
	next.Activity.StartedAt = eventMillis(record.Event)
	next.Activity.StateStartedAt = next.Activity.StartedAt
	next.Run.Status = "running"
	next.Run.RunID = firstString(data["run_id"], record.Event.RunID)
	next.Run.Turn = 0
	next.Run.QueuePosition = 0
	next.Run.WaitingBehind = ""
	next.Run.WaitingBehindSessionID = ""
	next.Run.Partial = ""
	next.Run.LastStopReason = ""
	next.Run.LastStopDetail = ""
	next.Run.LastRunID = ""
	next.Run.ResultLabel = ""
	next.takeQueuedID(stringValue(data["user_message_id"]))
	next.Activity.DispatchAlarm = false
	return next
}

func projectRunStopped(next Snapshot, record Record, data map[string]any) Snapshot {
	if stringValue(data["reason"]) == "model_stream_exhausted" {
		next = projectModelConnectionRetry(next, record, map[string]any{"turn": data["turns"], "partial": true})
	}
	next.Activity.StateStartedAt = eventMillis(record.Event)
	next.ModelBusy = nil
	status := "idle"
	if boolValue(data["queue_held"]) {
		status = "held"
	}
	next.Run = Run{Status: status, QueuePosition: next.QueuedMessages, LastStopReason: stringValue(data["reason"]), LastStopDetail: stringValue(data["detail"]), LastRunID: record.Event.RunID}
	next.Activity.Stage = "wait_user"
	next.Activity.StageState = "enter"
	next.Activity.ActiveTool = ""
	if stringValue(data["reason"]) == "tool_errors" {
		next.Activity.DispatchAlarm = true
	}
	if next.PendingApproval != nil && next.PendingApproval.RunID == record.Event.RunID {
		next.PendingApproval = nil
	}
	return next
}

func projectStage(next Snapshot, record Record, data map[string]any) Snapshot {
	stage, state := stringValue(data["stage"]), stringValue(data["state"])
	if stage == "wait_user" && boolValue(data["credential_setup"]) && next.PendingApproval == nil && next.Run.Status != "stopping" {
		if state == "enter" {
			next.Run.Status = "paused"
			next.Run.PausedFor = "credential"
		} else if next.Run.Status == "paused" {
			next.Run.Status = "running"
		}
	}
	if stage != next.Activity.Stage || state != next.Activity.StageState {
		next.Activity.StateStartedAt = eventMillis(record.Event)
	}
	next.Run.Turn = intValue(data["turn"])
	next.Activity.StageState = state
	if stage == "compact" {
		next.Activity.CompactionReason = stringValue(data["reason"])
	}
	if state == "enter" {
		next.Activity.Stage = stage
		if stage == "assemble" {
			next.Activity.CompletedStages = []string{}
		}
	} else if !contains(next.Activity.CompletedStages, stage) {
		next.Activity.CompletedStages = appendCopy(next.Activity.CompletedStages, stage)
	}
	return next
}

func projectModelDelta(next Snapshot, record Record, data map[string]any, live bool) Snapshot {
	next.Activity.Stream = touchStream(next.Activity.Stream, record.Event, data, true)
	// a delta mutates exactly ONE entry — the turn it belongs to
	// — so only that entry is copied. Deep-copying the whole transcript
	// per delta was the rest of the startup cost once the JSON round-trip
	// was gone. The other entries are shared with the previous snapshot
	// and are never mutated without being cloned first, so Next stays pure.
	var entry *ChatEntry
	if live {
		entry = chatTurn(next.Chat, record.Event.RunID, intValue(data["turn"]))
	} else {
		next.Chat, entry = chatWithMutableTurn(next.Chat, record.Event.RunID, intValue(data["turn"]))
	}
	if entry != nil {
		if stringValue(data["kind"]) == "reasoning" {
			if entry.ThinkingStartedMS == 0 {
				entry.ThinkingStartedMS = eventMillis(record.Event)
			}
			entry.Reasoning += stringValue(data["text"])
		}
		if stringValue(data["kind"]) == "content" {
			if entry.ThinkingStartedMS > 0 && entry.ThinkingEndedMS == 0 {
				entry.ThinkingEndedMS = eventMillis(record.Event)
			}
			entry.Text += stringValue(data["text"])
		}
	}
	if stringValue(data["kind"]) == "content" {
		next.Run.Partial += stringValue(data["text"])
	}
	return next
}

func projectModelResponse(next Snapshot, record Record, data map[string]any) Snapshot {
	next.ModelBusy = nil
	next.Run.Partial = ""
	next.ModelTurns++
	next.Activity.LastTimings = mapValue(data["timings"])
	next.Activity.Stream = touchStream(next.Activity.Stream, record.Event, data, false)
	next.Activity.Stream.Done = true
	next.Activity.Stream.ReasoningTokens = intValue(data["reasoning_tokens"])
	next.Activity.Stream.Timings = mapValue(data["timings"])
	// A response changes several fields on one entry. It is one event per
	// turn, not the streamed-token path, and must not mutate a snapshot a
	// reader may already hold.
	next.Chat = next.mutableChat()
	entry := chatTurn(next.Chat, record.Event.RunID, intValue(data["turn"]))
	if entry == nil {
		next.Chat = append(next.Chat, ChatEntry{Type: "agent", Key: "turn:" + turnKey(record.Event, data), RunID: record.Event.RunID, Turn: intValue(data["turn"]), AgentRole: "b"})
		entry = &next.Chat[len(next.Chat)-1]
	}
	if content := stringValue(data["content"]); content != "" {
		entry.Text = content
		// item 343: the recorded time of this answer, the same on every replay.
		entry.RespondedAt = record.Event.TS
	}
	entry.ReasoningTokens = intValue(data["reasoning_tokens"])
	entry.ReasoningTokensEstimated = boolValue(data["reasoning_tokens_estimated"])
	entry.Done = true
	if entry.ThinkingStartedMS > 0 {
		if entry.ThinkingEndedMS == 0 {
			entry.ThinkingEndedMS = eventMillis(record.Event)
		}
		duration := entry.ThinkingEndedMS - entry.ThinkingStartedMS
		entry.ThinkingMS = &duration
	}
	for _, call := range toolCalls(data["tool_calls"]) {
		entry.ToolCallIDs = append(entry.ToolCallIDs, call.ID)
	}
	next.rememberLastSaid(*entry)
	return next
}

func projectToolProgress(next Snapshot, record Record, data map[string]any) Snapshot {
	if boolValue(data["run_started"]) && next.Activity.StartedAt == 0 {
		next.Activity.StartedAt = eventMillis(record.Event)
		next.Activity.StateStartedAt = next.Activity.StartedAt
	}
	if boolValue(data["tool_started"]) {
		next.Activity.ToolStartedAt = eventMillis(record.Event)
		next.Activity.StateStartedAt = next.Activity.ToolStartedAt
		next.Activity.ToolTarget = shortToolTarget(mapValue(data["args"]))
		next.Activity.ToolLastLine = ""
	}
	if line := stringValue(data["line"]); line != "" {
		next.Activity.ToolLastLine = line
	}
	return next
}

func projectToolResult(next Snapshot, record Record, data map[string]any, live bool) Snapshot {
	if exposedToolResult(data) {
		next.ExternalContentSeen = true
		if source := stringValue(data["outside_source"]); source != "" {
			next.OutsideSource = source
		}
	}
	if !boolValue(data["delegate_update"]) {
		next.Activity.StateStartedAt = eventMillis(record.Event)
		next.Activity.ActiveTool = ""
		next.Activity.ToolStartedAt, next.Activity.ToolTarget, next.Activity.ToolLastLine = 0, "", ""
		next.Tools = cloneTools(next.Tools)
		for index := range next.Tools {
			if next.Tools[index].Name == stringValue(data["name"]) {
				next.Tools[index].Calls++
				break
			}
		}
	}
	// Store owns its live snapshot. A tool result changes one already-indexable
	// row, so copying every retained chat would make this event grow with history.
	if !live {
		next.Chat = next.mutableChat()
	}
	if index := chatCallIndex(next.Chat, stringValue(data["call_id"])); index >= 0 {
		entry := &next.Chat[index]
		if taskWriteArgs(entry) != nil && boolValue(data["ok"]) {
			// A task write changes only the old and new cards. Keep the old
			// tool row for replay and mark it superseded in the live patch.
			if priorIndex := next.taskIndex(); priorIndex >= 0 && priorIndex != index {
				prior := &next.Chat[priorIndex]
				prior.Result = cloneMap(prior.Result)
				prior.Result["task_list_replaced"] = true
			}
			next.taskCard, next.taskCallID = index+1, entry.CallID
		}
		entry.Result = cloneMap(data)
		if entry.Name == "visualization" {
			// item 38k: a chart saved by the old form is drawn by the new elements
			if saved, ok := frame.Saved(entry.Result["visualization"]); ok {
				entry.Result["visualization"] = saved.Record()
			}
		}
		entry.Content = stringValue(data["preview"])
		if boolValue(data["ok"]) && hasLocatedOutput(*entry) {
			entry.ToolWorkspace = next.WorkspaceDir
		}
	}
	return next
}

func exposedToolResult(data map[string]any) bool {
	// item 359: a reply from a service saved in his settings is not outside content
	if boolValue(data["own_service"]) || (stringValue(data["name"]) == "read_file" && boolValue(data["user_attachment_read"])) {
		return false
	}
	return boolValue(data["ok"]) &&
		(boolValue(data["untrusted"]) || (stringValue(data["name"]) == "call_service" && data["status"] != nil))
}

func hasLocatedOutput(entry ChatEntry) bool {
	hasLocation := func(file map[string]any) bool {
		name, _ := file["path"].(string)
		location, _ := file["location"].(string)
		return location == "workspace" || strings.HasSuffix(strings.ToLower(name), ".svg")
	}
	if files, ok := entry.Result["files"].([]any); ok {
		for _, file := range files {
			if hasLocation(eventMap(file)) {
				return true
			}
		}
		return false
	}
	if file := entry.Result["file"]; file != nil {
		return hasLocation(eventMap(file))
	}
	return (entry.Name == "write_file" || entry.Name == "edit_file") && entry.Args != nil && hasLocation(*entry.Args)
}

func projectMessageAppended(next, previous Snapshot, record Record) (Snapshot, error) {
	var wrapper events.MessageAppendData
	if err := decode(record.Event.Data, &wrapper); err != nil {
		return previous, err
	}
	if wrapper.Message.Role == "user" {
		if !next.firstUserSeen && next.AgentJob == nil {
			next.firstUserSeen = true
			next.AgentJob = wrapper.Message.AgentMail.Job()
		}
		next.InitialAgentPending = false
	}
	if source := events.OutsideAttachment(wrapper.Message.Attachments); source != "" {
		next.ExternalContentSeen = true
		next.OutsideSource = source
	}
	if wrapper.Message.Role == "assistant" && wrapper.Message.ScheduledReport != "" {
		next.Messages = append(next.mutableMessages(), wrapper.Message)
		next.Chat = append(next.mutableChat(), ChatEntry{Type: "agent", Key: wrapper.Message.ID, RunID: record.Event.RunID,
			Turn: wrapper.Message.Turn, AgentRole: "b", Text: wrapper.Message.Content, RespondedAt: record.Event.TS, Done: true})
		next.rememberLastSaid(next.Chat[len(next.Chat)-1])
		return next, nil
	}
	next.Messages = next.mutableMessages()
	if wrapper.Message.Category == contextmgr.RefreshedRead || wrapper.Message.Role == "harness" && (wrapper.Message.Category == "standing_rules" || wrapper.Message.Category == "user_excerpt") {
		next.Messages = contextmgr.InsertRefreshedReads(next.Messages, wrapper.Message)
		return next, nil
	}
	if wrapper.Message.Category == "summary" {
		at := min(1, len(next.Messages))
		if wrapper.Message.Role == "harness" {
			at = 0
			if wrapper.MergedSummary {
				for at < len(next.Messages) && contextmgr.IsSummary(next.Messages[at]) {
					at++
				}
			}
		}
		next.Messages = append(next.Messages[:at], append([]events.Message{wrapper.Message}, next.Messages[at:]...)...)
	} else {
		next.Messages = append(next.Messages, wrapper.Message)
	}
	if wrapper.Message.Role == "user" && slices.Contains(next.QueuedMessageIDs, wrapper.Message.ID) {
		// Queued delivery moves the message in model history. The existing
		// transcript row keeps the position at which the operator typed it.
		return next, nil
	}
	next.Chat = next.mutableChat()
	if wrapper.Message.Role == "harness" && wrapper.Message.Category == "task_nudge" {
		next.Chat = append(next.Chat, ChatEntry{Type: "notice", Key: "task-nudge:" + wrapper.Message.ID, RunID: record.Event.RunID,
			Turn: wrapper.Message.Turn, Text: wrapper.Message.Content})
	} else if wrapper.Message.Category == "summary" && wrapper.Message.Role != "harness" {
		next.Chat = append(next.Chat, ChatEntry{Type: "summary", Key: "message:" + wrapper.Message.ID, Text: summaryTranscript(wrapper.Message.Content)})
	} else if wrapper.Message.Role == "user" {
		if wrapper.StartNotice != "" {
			next.Chat = append(next.Chat, ChatEntry{Type: "notice", Key: "event:" + strconv.FormatInt(record.Event.Seq, 10), Text: wrapper.StartNotice})
		}
		sentText, _ := record.Event.Body.(string)
		name := wrapper.Message.ScheduleName
		if name == "" && sentText != "" {
			name, _, _ = strings.Cut(wrapper.Message.Content, "\n\n")
		}
		entry := ChatEntry{Type: "user", RequestID: wrapper.Message.RequestID, Key: "message:" + wrapper.Message.ID, Text: wrapper.Message.Content, Attachments: append([]events.Attachment(nil), wrapper.Message.Attachments...), ScheduledTextAvailable: sentText != "", ScheduleName: name, AgentMail: wrapper.Message.AgentMail, PlaceLabel: wrapper.Message.PlaceLabel}
		if name != "" || entry.AgentMail != nil {
			entry.RespondedAt = record.Event.TS
		}
		next.Chat = append(next.Chat, entry)
		next.rememberLastSaid(next.Chat[len(next.Chat)-1])
	}
	if wrapper.Message.Role == "assistant" {
		if entry := chatTurnAny(next.Chat, wrapper.Message.Turn); entry != nil {
			if content := wrapper.Message.Content; content != "" && !wrapper.Message.ScheduledDraft {
				entry.Text = content
			}
			entry.Reasoning = wrapper.Message.Reasoning
			entry.ToolCallIDs = entry.ToolCallIDs[:0]
			for _, call := range wrapper.Message.ToolCalls {
				entry.ToolCallIDs = append(entry.ToolCallIDs, call.ID)
			}
			entry.Done = true
			if !wrapper.Message.ScheduledDraft {
				next.rememberLastSaid(*entry)
			}
		}
	}
	if wrapper.Message.Role == "tool" {
		if entry := chatCall(next.Chat, wrapper.Message.ToolCallID); entry != nil {
			entry.Content = wrapper.Message.Content
		}
	}
	if reply := wrapper.Reply; wrapper.Message.Role == "user" && reply != nil && reply.Role == "assistant" {
		next.Messages = append(next.Messages, *reply)
		next.Chat = append(next.Chat, ChatEntry{Type: "agent", Key: "message:" + reply.ID, RunID: record.Event.RunID, AgentRole: "b", Text: reply.Content, Done: true})
		next.rememberLastSaid(next.Chat[len(next.Chat)-1])
	}
	return next, nil
}

func projectMessageUpdated(next Snapshot, data map[string]any, body any) Snapshot {
	if text, ok := body.(string); ok && text != "" && next.Origin == "scheduled" {
		key := "message:" + stringValue(data["id"])
		for index, entry := range next.Chat {
			if entry.Type == "user" && entry.Key == key {
				next.Chat = next.mutableChat()
				next.Chat[index].ScheduledTextAvailable = true
				next.Chat[index].ScheduleName, _, _ = strings.Cut(entry.Text, "\n\n")
				return next
			}
		}
	}
	next.Messages = next.mutableMessages()
	patch := eventMap(data["patch"])
	for index := range next.Messages {
		if next.Messages[index].ID != stringValue(data["id"]) {
			continue
		}
		if value, ok := patch["content"]; ok {
			next.Messages[index].Content = stringValue(value)
		}
		if value, ok := patch["tokens"]; ok {
			next.Messages[index].Tokens = intValue(value)
		}
		if value, ok := patch["filed"]; ok {
			next.Messages[index].Filed = stringValue(value)
			next.Messages[index].Estimated = true
			next.Chat = next.mutableChat()
			if entry := chatCall(next.Chat, next.Messages[index].ToolCallID); entry != nil && entry.Result != nil {
				entry.Result = cloneMap(entry.Result)
				entry.Result["filed"] = true
			}
		}
		if value, ok := patch["elided"]; ok {
			next.Messages[index].Elided = boolValue(value)
		}
		if value, ok := patch["tool_calls"]; ok {
			next.Messages[index].ToolCalls = toolCalls(value)
			next.Chat = next.mutableChat()
			if entry := chatTurnAny(next.Chat, next.Messages[index].Turn); entry != nil {
				entry.ToolCallIDs = nil
			}
		}
	}
	return next
}

func projectMessagesReminted(next Snapshot, data map[string]any) Snapshot {
	// rule 7: restore gave later copies of a repeated id new ids.
	// Each change names its position, so only that copy is renamed, and a
	// replay applies it once and never needs it again.
	next.Messages = next.mutableMessages()
	changes, _ := data["reminted"].([]any)
	for _, raw := range changes {
		change := eventMap(raw)
		index := intValue(change["index"])
		if index >= 0 && index < len(next.Messages) && next.Messages[index].ID == stringValue(change["from"]) {
			next.Messages[index].ID = stringValue(change["to"])
		}
	}
	return next
}

func projectMessageRemoved(next Snapshot, data map[string]any) Snapshot {
	id := stringValue(data["id"])
	next.Messages = next.mutableMessages()
	removed := events.Message{}
	kept := next.Messages[:0]
	for _, message := range next.Messages {
		if message.ID == id {
			removed = message
			continue
		}
		kept = append(kept, message)
	}
	next.Messages = kept
	if stringValue(data["reason"]) == "queued_delivery" {
		return next
	}
	next.Chat = next.mutableChat()
	if removed.Category == "summary" || removed.Role == "user" {
		next.Chat = removeChatKey(next.Chat, "message:"+removed.ID)
	} else if removed.Role == "tool" {
		next.Chat = removeChatKey(next.Chat, "tool:"+removed.ToolCallID)
	} else if removed.Role == "assistant" {
		next.Chat = removeAssistantTurn(next.Chat, removed.Turn)
	}
	if removed.Role == "assistant" || removed.Role == "user" && next.lastSaidKey == "message:"+removed.ID {
		next.recoverLastSaid()
	}
	return next
}

func projectMessageQueued(next Snapshot, runID string, data map[string]any) Snapshot {
	position := intValue(data["position"])
	if position == 0 {
		next.takeQueuedID(stringValue(data["message_id"]))
		return next
	}
	// A new pending queue starts at one. Older journals can omit the
	// previous delivery after a history replacement. A run-scoped return
	// to the composer uses its own transient position and is not a reset.
	if runID == "" && position == 1 && stringValue(data["message_id"]) != "" {
		next.QueuedMessages = 0
		next.QueuedMessageIDs = nil
	}
	next.QueuedMessages++
	// the id, so a restart can rebuild the queue and not just
	// its length.
	if id := stringValue(data["message_id"]); id != "" {
		next.QueuedMessageIDs = append(append([]string(nil), next.QueuedMessageIDs...), id)
	}
	return next
}

func projectBudgetEvent(next, previous Snapshot, record Record) (Snapshot, error) {
	var budget events.Budget
	if err := decode(record.Event.Data, &budget); err != nil {
		return previous, err
	}
	next.Budget = budget
	next.Tools = cloneTools(next.Tools)
	for index := range next.Tools {
		if value, ok := next.Budget.ToolSchemaTokens[next.Tools[index].Name]; ok {
			next.Tools[index].SchemaTokens = value
		}
		if value, ok := next.Budget.ToolMarginalTokens[next.Tools[index].Name]; ok {
			next.Tools[index].MarginalTokens = value
		}
	}
	return next, nil
}

func projectApprovalDecided(next Snapshot, record Record, data map[string]any) Snapshot {
	next.Activity.StateStartedAt = eventMillis(record.Event)
	decision := stringValue(data["decision"])
	if decision == "session" && data["untrusted_operator"] == true {
		next.UntrustedConfirmOff = true
	}
	if decision != "superseded" && decision != "dismissed" {
		next.Run.Status = "running"
	}
	if data["auto_allowed"] == true {
		if next.PendingApproval != nil && next.PendingApproval.Event != nil && stringValue(eventMap(next.PendingApproval.Event.Data)["call_id"]) == stringValue(data["call_id"]) {
			next.Chat = next.mutableChat()
			for index := len(next.Chat) - 1; index >= 0; index-- {
				if next.Chat[index].Key == next.PendingApproval.Key {
					next.Chat[index].Decision = decision
					break
				}
			}
			next.PendingApproval = nil
		}
		event := stripDiagnostic(record.Event)
		next.Chat = next.appendChat(ChatEntry{Type: "notice", Key: "event:" + strconv.FormatInt(record.Event.Seq, 10), RunID: record.Event.RunID, Event: &event})
		return next
	}
	next.Chat = next.mutableChat()
	for index := len(next.Chat) - 1; index >= 0; index-- {
		if next.Chat[index].Type == "notice" && next.Chat[index].Event != nil && stringValue(eventMap(next.Chat[index].Event.Data)["call_id"]) == stringValue(data["call_id"]) {
			next.Chat[index].Decision = stringValue(data["decision"])
			next.Chat[index].Answer = stringValue(data["answer"])
			next.Chat[index].DecisionNote = stringValue(data["reason"])
			// he reads in the morning what was asked and why it was refused.
			if data["unanswered"] == true {
				next.Chat[index].Decision = "unanswered"
			}
			break
		}
	}
	if next.PendingApproval != nil && next.PendingApproval.Event != nil && stringValue(eventMap(next.PendingApproval.Event.Data)["call_id"]) == stringValue(data["call_id"]) {
		next.PendingApproval = nil
	}
	return next
}

func projectCompaction(next Snapshot, data map[string]any) Snapshot {
	next.Activity.CompactionSerial++
	next.CompactionCount++
	next.CompactionTokenDelta += intValue(data["after"]) - intValue(data["before"])
	// The meter follows the compaction immediately rather than waiting for
	// the next measured request. The freed tokens come off the compactible
	// categories only; the fixed prefix is a floor, never zero.
	next.Budget = compactedBudget(next.Budget, intValue(data["before"]), intValue(data["after"]))
	affected := map[string]bool{}
	for _, id := range stringValues(data["affected_ids"]) {
		affected[id] = true
	}
	if len(affected) > 0 {
		next.Chat = next.mutableChat()
		var retained []events.CompactionResult
		for _, message := range next.Messages {
			if !affected[message.ID] || message.Role != "tool" {
				continue
			}
			if entry := chatCall(next.Chat, message.ToolCallID); entry != nil && entry.Result != nil {
				entry.Result = cloneMap(entry.Result)
				entry.Result["model_shortened"] = true
				entry.Result["model_kept_bytes"] = 0
				path := stringValue(entry.Result["saved_path"])
				if len(retained) < 6 && (strings.HasPrefix(path, ".agentb-tool-results/v1/") || strings.HasPrefix(path, ".agentb-tool-results/v2/")) {
					retained = append(retained, events.CompactionResult{Reference: message.ID, Path: path})
				}
			}
		}
		if data["retained_results"] == nil && len(retained) > 0 {
			data["retained_results"] = retained
		}
	}
	var cuts []map[string]any
	if decode(data["trimmed_calls"], &cuts) == nil && len(cuts) > 0 {
		next.Chat = next.mutableChat()
		for _, cut := range cuts {
			if entry := chatCall(next.Chat, stringValue(cut["call_id"])); entry != nil && entry.Result != nil {
				entry.Result = cloneMap(entry.Result)
				entry.Result["model_shortened"] = true
				entry.Result["model_kept_bytes"] = intValue(cut["kept_bytes"])
				entry.Result["model_removed_bytes"] = intValue(cut["removed_bytes"])
			}
		}
	}
	if stringValue(data["kind"]) == "prune" {
		next.Messages = next.mutableMessages()
		for index, message := range next.Messages {
			if affected[message.ID] {
				next.Messages[index].Content = contextmgr.PruneStub(message)
				next.Messages[index].Elided = true
			}
		}
	}
	if kind := stringValue(data["kind"]); kind == "summarize" || kind == "fresh" || kind == "prune+fresh" || kind == "merge" {
		removed := map[string]bool{}
		for _, id := range stringValues(data["affected_ids"]) {
			removed[id] = true
		}
		kept := make([]events.Message, 0, len(next.Messages))
		for _, message := range next.Messages {
			if !removed[message.ID] {
				kept = append(kept, message)
			}
		}
		next.Messages = kept
	}
	return next
}
