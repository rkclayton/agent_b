package main

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"harness/internal/events"
	"harness/internal/projection"
	"harness/internal/session"
	"harness/internal/tools"
)

const chatListRecordLimit = 64 << 10

type cachedChatListRecord struct {
	Schema                int
	Size, Modified, Floor int64
	View                  projection.Snapshot
	LastSaid              string
}

func retainedListPath(writers *events.Writers, journal string) string {
	return projection.CacheEntryPath(writers.ProjectionCacheDir(), journal) + ".list"
}

func readRetainedList(writers *events.Writers, journal string) (cachedChatListRecord, bool) {
	var record cachedChatListRecord
	file, err := os.Open(retainedListPath(writers, journal))
	if err != nil {
		return record, false
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, chatListRecordLimit+1))
	if err != nil || len(raw) > chatListRecordLimit || json.Unmarshal(raw, &record) != nil {
		return record, false
	}
	// A missing or modified journal goes through ordinary startup recovery, including its queue.
	_, dateErr := time.Parse(time.RFC3339Nano, record.View.CreatedAt)
	info, err := os.Stat(journal)
	return record, err == nil && dateErr == nil && record.Floor >= 0 && len(record.LastSaid) <= 480 && record.View.PendingApproval == nil && record.View.ModelBusy == nil && record.View.ModelUnreachable == nil && info.Size() == record.Size && info.ModTime().UnixNano() == record.Modified &&
		record.Schema == 4 && record.View.ID != "" && filepath.Base(journal) == record.View.ID+".jsonl" && record.View.Run.Status == "idle" && record.View.QueuedMessages == 0 && len(record.View.QueuedMessageIDs) == 0 &&
		len(record.View.Chat)+len(record.View.Messages)+len(record.View.Timeline) == 0
}

func writeRetainedList(writers *events.Writers, view projection.Snapshot) error {
	if view.Run.Status != "idle" || view.QueuedMessages != 0 || len(view.QueuedMessageIDs) != 0 ||
		view.PendingApproval != nil || view.ModelBusy != nil || view.ModelUnreachable != nil {
		return nil
	}
	if _, err := time.Parse(time.RFC3339Nano, view.CreatedAt); err != nil {
		return nil
	}
	ids := make(map[string]bool, len(view.Messages))
	for _, message := range view.Messages {
		if message.ID != "" && ids[message.ID] {
			return nil // A duplicate needs the normal startup repair and global ID floor.
		}
		ids[message.ID] = true
	}
	floor := snapshotIDFloor(view, 0)
	if view.LastActivity == "" {
		for i := len(view.Timeline) - 1; i >= 0; i-- {
			event := view.Timeline[i]
			if event.Type != events.MessageAppended {
				continue
			}
			data, _ := event.Data.(map[string]any)
			var role string
			switch message := data["message"].(type) {
			case events.Message:
				role = message.Role
			case map[string]any:
				role, _ = message["role"].(string)
			}
			if role == "user" || role == "assistant" {
				view.LastActivity = event.TS
				break
			}
		}
	}
	return writeChatListRecord(writers, view, floor)
}

func writeChatListRecord(writers *events.Writers, view projection.Snapshot, floor int64) error {
	if view.ListActivity != "" {
		view.LastActivity = view.ListActivity
	}
	info, err := os.Stat(view.LogPath)
	if err != nil {
		return err
	}
	lastSaid := view.LastSaid
	view = projection.Snapshot{
		SchemaVersion: view.SchemaVersion, Complete: view.Complete, ID: view.ID, Label: view.Label,
		AgentJob: view.AgentJob, AgentID: view.AgentID, OwnerID: view.OwnerID, AgentName: view.AgentName, ConnectionID: view.ConnectionID, BConnection: view.BConnection,
		Permissions: view.Permissions, Role: view.Role, ReadOnlyHistory: view.ReadOnlyHistory, CreatedAt: view.CreatedAt, LastActivity: view.LastActivity, Folder: view.Folder,
		Workspace: view.Workspace, WorkspaceDir: view.WorkspaceDir, WorkspaceMissing: view.WorkspaceMissing, Scratch: view.Scratch,
		Run:    projection.Run{Status: view.Run.Status, LastStopReason: view.Run.LastStopReason},
		Closed: view.Closed, NamePinned: view.NamePinned, TitleRetry: view.TitleRetry, Origin: view.Origin, Owner: view.Owner,
		Runnable: view.Runnable, HistoryTotal: max(view.HistoryTotal, len(view.Chat)),
	}
	raw, err := json.Marshal(cachedChatListRecord{Schema: 4, Size: info.Size(), Modified: info.ModTime().UnixNano(), Floor: floor, View: view, LastSaid: lastSaid})
	if err != nil {
		return err
	}
	if len(raw) > chatListRecordLimit {
		return errors.New("chat list record exceeds its size limit")
	}
	path := retainedListPath(writers, info.Name())
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	part := path + ".part"
	if err := os.WriteFile(part, raw, 0600); err != nil {
		return err
	}
	if err := tools.AtomicReplace(part, path); err != nil {
		_ = os.Remove(part)
		return err
	}
	return nil
}

func registerDeferredChat(writers *events.Writers, registry *session.Registry, bus *events.Bus, projector *projection.Store,
	path string, record cachedChatListRecord, floor int64, reportFailure func(string, error)) {
	view := record.View
	view.ListIDFloor = record.Floor
	view.LastSaid = record.LastSaid
	registry.ReserveChatIDs([]string{view.ID})
	created, _ := time.Parse(time.RFC3339Nano, view.CreatedAt)
	load := sync.OnceValues(func() (projection.Snapshot, error) {
		value, err := readRetainedProjection(path)
		// The transcript keeps history. The next run rebuilds context
		// for the chat's selected folder only.
		value.ProjectContent, value.MemoryContent, value.MemoryPath = "", "", ""
		value.ProjectFiles, value.ProjectNotes, value.ProjectRoots = nil, nil, nil
		return value, err
	})
	registry.DeferChat(session.ListEntry{Created: created, Scratch: view.Scratch, TitleRetry: view.TitleRetry,
		ID: view.ID, Label: view.Label, AgentID: view.AgentID, Workspace: view.WorkspaceDir, Role: view.Role,
		Status: view.Run.Status, Closed: view.Closed,
	}, func() {
		snapshot, err := load()
		if err == nil {
			_, _, _, err = restoreProjectedChat(registry, bus, snapshot, floor)
		}
		if err != nil {
			projector.Delete(view.ID)
			reportFailure(path, err)
		}
	})
	projector.SeedChatList(view, load)
}

// Checkpoint a bounded row when an idle chat changes. Interrupted runs, queued
// work and pending approvals retain their ordinary journal recovery path.
func applyWithListRecord(writers *events.Writers, store *projection.Store) func(events.Event, events.LogCursor) {
	return func(event events.Event, cursor events.LogCursor) {
		store.Apply(event, cursor)
		if cursor.Offset == 0 || event.SessionID == "" || filepath.Base(event.SessionID) != event.SessionID {
			return
		}
		switch event.Type {
		case events.SessionCreated:
			if data, ok := event.Data.(map[string]any); ok && data["restored"] == true {
				return
			}
		case events.RunStopped, events.SessionUpdated, events.SessionRenamed, events.BudgetEvent, events.MessageAppended, events.MessageRemoved:
		default:
			return
		}
		view, ok := store.CurrentChat(event.SessionID, false)
		if !ok || view.Stale || view.CreatedAt == "" || view.Run.Status != "idle" || view.QueuedMessages != 0 || len(view.QueuedMessageIDs) != 0 || view.PendingApproval != nil || view.ModelBusy != nil || view.ModelUnreachable != nil {
			return
		}
		view.LogPath = filepath.Join(writers.ChatDir(), event.SessionID+".jsonl")
		if err := writeChatListRecord(writers, view, view.ListIDFloor); err != nil {
			logChatListCacheFailure(event.SessionID, err)
		}
	}
}
