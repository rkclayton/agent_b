package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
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
	info, err := os.Stat(journal)
	return record, err == nil && info.Size() == record.Size && info.ModTime().UnixNano() == record.Modified &&
		record.Schema == 1 && record.View.ID != "" && filepath.Base(journal) == record.View.ID+".jsonl" && record.View.Run.Status == "idle" && record.View.QueuedMessages == 0 && len(record.View.QueuedMessageIDs) == 0 &&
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
	info, err := os.Stat(view.LogPath)
	if err != nil {
		return err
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
	view = projection.Snapshot{
		SchemaVersion: view.SchemaVersion, Complete: view.Complete, ID: view.ID, Label: view.Label,
		AgentID: view.AgentID, OwnerID: view.OwnerID, AgentName: view.AgentName, ConnectionID: view.ConnectionID, BConnection: view.BConnection,
		Role: view.Role, ReadOnlyHistory: view.ReadOnlyHistory, CreatedAt: view.CreatedAt, LastActivity: view.LastActivity, Folder: view.Folder,
		Workspace: view.Workspace, WorkspaceDir: view.WorkspaceDir, WorkspaceMissing: view.WorkspaceMissing, Scratch: view.Scratch,
		Run:    projection.Run{Status: view.Run.Status, LastStopReason: view.Run.LastStopReason},
		Closed: view.Closed, NamePinned: view.NamePinned, Origin: view.Origin, Owner: view.Owner,
		Runnable: view.Runnable, HistoryTotal: max(view.HistoryTotal, len(view.Chat)),
	}
	raw, err := json.Marshal(cachedChatListRecord{Schema: 1, Size: info.Size(), Modified: info.ModTime().UnixNano(), Floor: floor, View: view})
	if err != nil || len(raw) > chatListRecordLimit {
		return err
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
	registry.ReserveChatIDs([]string{view.ID})
	created, _ := time.Parse(time.RFC3339Nano, view.CreatedAt)
	registry.DeferChat(session.ListEntry{Created: created, Scratch: view.Scratch,
		ID: view.ID, Label: view.Label, AgentID: view.AgentID, Workspace: view.WorkspaceDir,
		Status: view.Run.Status, Closed: view.Closed,
	}, func() {
		snapshot, _, err := readRetainedProjection(writers.ProjectionCacheDir(), projection.NewCache(), path)
		if err == nil {
			_, _, _, err = restoreProjectedChat(registry, bus, snapshot, floor)
		}
		if err != nil {
			projector.Delete(view.ID)
			reportFailure(path, err)
		}
	})
	projector.SeedChatList(view)
}
