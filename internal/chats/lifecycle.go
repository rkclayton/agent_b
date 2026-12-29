package chats

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"harness/internal/chatstore"
	"harness/internal/cron"
	"harness/internal/events"
	"harness/internal/session"
)

// CreateInput is a new chat as the page or a phone asks for it.
type CreateInput struct {
	Label           string `json:"label"`
	AgentID         string `json:"agent_id"`
	ConnectionID    string `json:"connection_id"`
	SourceSessionID string `json:"source_session_id"`
	Role            string `json:"role"`
	Repository      string `json:"repository"`
	Folder          string `json:"folder"`
}

func (s *Chats) Create(ctx context.Context, body CreateInput, paired bool) (int, any, error) {
	d := s.deps()
	if body.SourceSessionID != "" {
		if body.Label != "" || body.AgentID != "" || body.ConnectionID != "" || body.Role != "" || body.Repository != "" || body.Folder != "" {
			return 0, nil, refuse(400, "source_session_id cannot be combined with overrides", "session")
		}
		item, err := s.registry.CreateOperatorLike(body.SourceSessionID)
		if err != nil {
			if !strings.Contains(err.Error(), "source session not found") {
				return 0, nil, refuse(400, err.Error(), "session")
			}
			item, err = s.registry.CreateOperatorRole("", d.DefaultAgent(), "", "b")
			if err != nil {
				return 0, nil, refuse(400, err.Error(), "session")
			}
		}
		if d.Runner != nil {
			d.Runner.PublishBudget(ctx, item)
		}
		return 201, map[string]any{"session": item.Snapshot()}, nil
	}
	if body.ConnectionID != "" {
		if runnable, reason := s.registry.ConnectionRunnable(body.ConnectionID); !runnable {
			return 0, nil, refuse(http.StatusBadRequest, reason, "connection_id")
		}
	}

	if body.AgentID == "" {
		body.AgentID = d.DefaultAgent()
	}
	role := body.Role
	if role == "" {
		role = "b"
	}
	if runnable, reason := s.registry.AgentRoleRunnable(body.AgentID, role); body.ConnectionID == "" && !runnable {
		return 0, nil, refuse(400, reason, "agent_id")
	}
	if !paired && body.ConnectionID == "" && role == "b" && d.NewChatFallback != nil {
		if alternate := d.NewChatFallback(body.AgentID, role); alternate != "" {
			if runnable, _ := s.registry.ConnectionRunnable(alternate); runnable {
				body.ConnectionID = alternate
			}
		}
	}
	var item *session.Session
	var err error
	if body.Folder != "" {
		if paired {
			defer s.LockMutation()()
			catalog, lookupErr := s.PhoneCatalog()
			if lookupErr != nil {
				return 0, nil, lookupErr
			}
			if path := catalog.Paths[body.Folder]; path != "" {
				if issue := workspaceHeadingIssue(path); issue != "" {
					return 404, map[string]string{"error": "folder_missing", "reason": issue}, nil
				}
				item, err = s.registry.CreateOperatorRole(body.Label, body.AgentID, path, "b", body.ConnectionID)
			} else {
				item, err = s.registry.CreateOperatorChatInFolder(body.Label, body.AgentID, body.Folder, body.ConnectionID)
			}
			if errors.Is(err, chatstore.ErrChatFolder) {
				return 0, nil, refuse(http.StatusBadRequest, "chat_folder_invalid", "folder")
			}
			if err == nil && catalog.Paths[body.Folder] == "" {
				path, _ := item.WorkspaceLocation()
				s.refreshMutation(item.ID, path)
			}
		} else if body.Repository != "" || !filepath.IsAbs(body.Folder) {
			return 0, nil, refuse(http.StatusBadRequest, "choose a local folder for this new chat", "folder")
		} else {
			item, err = s.registry.CreateWithPickedFolder(body.Label, body.AgentID, body.Folder, body.ConnectionID)
		}
	} else if body.Repository != "" {
		item, err = s.registry.CreateInRepository(body.Label, body.AgentID, body.Repository, body.ConnectionID)
	} else {
		item, err = s.registry.CreateOperatorRole(body.Label, body.AgentID, "", role, body.ConnectionID)
	}
	if err != nil {
		return 0, nil, refuse(400, err.Error(), "session")
	}

	if d.Runner != nil {
		d.Runner.PublishBudget(ctx, item)
	}
	answer := map[string]any{"session": item.Snapshot()}
	if !paired && body.Folder != "" {
		if path, scratch := item.WorkspaceLocation(); path != "" && !scratch {
			if _, err := s.changeHeading(chatstore.WorkspaceKey(path), path); err != nil {
				log.Print("chat folder list: could not keep a new chat's heading")
				answer["folder_notice"] = "The chat opened, but its folder could not be added to the list."
			}
		}
	}
	return 201, answer, nil
}

func (s *Chats) Reopen(id string) (int, any, error) {
	if err := s.registry.Reopen(id); err != nil {
		status := http.StatusConflict
		if strings.Contains(err.Error(), "not found") {
			status = http.StatusNotFound
		}
		return 0, nil, refuse(status, err.Error(), "session")
	}
	return http.StatusOK, map[string]string{"session_id": id}, nil
}

func (s *Chats) Close(id string) (int, any, error) {
	if err := s.registry.Close(id); err != nil {
		status := http.StatusConflict
		if strings.Contains(err.Error(), "not found") {
			status = http.StatusNotFound
		}
		return 0, nil, refuse(status, err.Error(), "session")
	}
	if runner := s.deps().Runner; runner != nil {
		runner.LapseSessionGrants(id)
	}
	return http.StatusOK, map[string]string{"session_id": id}, nil
}

func (s *Chats) Remove(id string) (int, any, error) {
	d := s.deps()
	item, ok := s.registry.Get(id)
	if !ok {
		return 0, nil, refuse(http.StatusNotFound, "session not found", "session")
	}
	// DELETE ON AN OPEN OR RUNNING CHAT IS ONE ACT. "if its live chat
	// you close the chat then delete it": a running run is stopped, the chat is
	// closed, and then it is deleted.
	if d.Schedules != nil && d.Scheduler != nil {
		d.Scheduler.CancelOwnedSchedules(id)
	}
	if item.IsRunning() && d.Scheduler != nil {
		d.Scheduler.Stop(id, false)
	}
	if !item.Snapshot().Closed {
		if err := s.registry.Close(id); err != nil {
			return 0, nil, refuse(http.StatusConflict, err.Error(), "session")
		}
	}
	// as 2py changed it: the journal, the scratch folder, its
	// attachments, its history entry and its tab go, and no copy is written;
	// what the chat produced elsewhere - memory notes and files written
	// into a repository - is not the chat and stays.
	inventory, warnings, err := s.Delete(item)
	if err != nil {
		return 0, nil, refuse(http.StatusConflict, err.Error(), "session")
	}
	return 200, map[string]any{"session_id": id, "inventory": inventory, "message": deletionMessage(1, warnings)}, nil
}

// ScheduleOwner is the chat a schedule belongs to.
func ScheduleOwner(item *session.Session) cron.ChatRef {
	return cron.ChatRef{ID: item.ID, CreatedAt: item.CreatedAt.UTC().Format(time.RFC3339Nano)}
}

func (s *Chats) Delete(item *session.Session) (events.SessionInventory, []string, error) {
	defer s.LockDeletion()()
	d := s.deps()
	id := item.ID
	workspace, scratch := item.WorkspaceLocation()
	captureWorkspace := workspace
	root := d.Root
	if !scratch {
		if entry, found, _ := chatstore.New(root).Find(id); found {
			workspace, scratch = entry.Path, true
		}
	}
	var finishFolder func() error
	var folderErr error
	if scratch && withinRoot(root, workspace) && !s.sharedFolder(workspace, id) {
		finishFolder, folderErr = chatstore.New(root).PrepareFolderDeletion(workspace, id, item.CreatedAt)
	}
	if d.Runner != nil {
		d.Runner.LapseSessionGrants(id)
	}
	// DELETE DELETES. No export is written; what was said is gone, and
	// every client — the paired phone included — is told so it drops its copy.
	var inventory events.SessionInventory
	remove := func() error {
		var err error
		inventory, err = s.registry.Delete(id)
		return err
	}
	var err error
	if d.Schedules == nil {
		err = remove()
	} else {
		err = d.Schedules.DeleteOwner(ScheduleOwner(item), remove)
	}
	if err != nil {
		return inventory, nil, err
	}
	if d.Projector != nil {
		d.Projector.Delete(id)
	}
	d.Bus.Publish(events.New(events.ChatDeleted, "", "", map[string]any{"session_id": id}))
	var warnings []string
	if finishFolder == nil || captureWorkspace != workspace {
		if err := d.RemoveCaptures(captureWorkspace, item); err != nil {
			warnings = append(warnings, "capture copies could not be removed")
		}
	}
	if d.FileUndo != nil {
		if err := d.FileUndo.DeleteChat(id); err != nil {
			log.Printf("chat undo cleanup failed: %v", err)
			warnings = append(warnings, "undo data could not be removed")
		}
	}
	if finishFolder != nil {
		folderErr = finishFolder()
	}
	if folderErr != nil {
		name, _ := filepath.Rel(root, workspace)
		reason := "could not be removed"
		if runtime.GOOS == "windows" && (errors.Is(folderErr, syscall.Errno(32)) || errors.Is(folderErr, syscall.Errno(33))) {
			reason = "in use by another program"
		} else if os.IsPermission(folderErr) {
			reason = "permission denied"
		}
		log.Printf("chat folder cleanup failed: %v", folderErr)
		warnings = append(warnings, fmt.Sprintf("Folder %q left on disk: %s", filepath.ToSlash(name), reason))
	}
	return inventory, warnings, nil
}

func (s *Chats) sharedFolder(workspace, id string) bool {
	root, _ := filepath.EvalSymlinks(workspace)
	for _, entry := range s.registry.ListEntries() {
		if entry.ID == id {
			continue
		}
		if withinRoot(workspace, entry.Workspace) {
			return true
		}
		if other, err := filepath.EvalSymlinks(entry.Workspace); err == nil && root != "" && withinRoot(root, other) {
			return true
		}
	}
	return false
}

func withinRoot(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func deletionMessage(count int, warnings []string) string {
	unit := "chats"
	if count == 1 {
		unit = "chat"
	}
	return strings.Join(append([]string{fmt.Sprintf("Deleted %d %s", count, unit)}, warnings...), " · ")
}

type DeleteAllInput struct {
	Confirm bool `json:"confirm"`
}

func (s *Chats) DeleteAll(_ context.Context, body DeleteAllInput, _ bool) (int, any, error) {
	if !body.Confirm {
		return 0, nil, refuse(400, "confirmation is required", "confirm")
	}
	d := s.deps()
	items := s.registry.ListEntries()
	if d.Schedules != nil && d.Scheduler != nil {
		for _, item := range items {
			d.Scheduler.CancelOwnedSchedules(item.ID)
		}
	}
	for _, item := range items {
		if item.IsRunning() {
			return 0, nil, refuse(http.StatusConflict, item.Label+" is running", "chat")
		}
	}
	deleted, warnings := 0, []string{}
	for _, item := range items {
		chat, found := s.registry.Get(item.ID)
		if !found {
			warnings = append(warnings, item.Label+" could not be opened for deletion")
			continue
		}
		if !chat.IsClosed() {
			if err := s.registry.Close(item.ID); err != nil {
				warnings = append(warnings, item.Label+" could not be closed")
				continue
			}
		}
		_, left, err := s.Delete(chat)
		if err != nil {
			log.Printf("delete all chat record failed: %v", err)
			warnings = append(warnings, item.Label+" could not be deleted")
			continue
		}
		deleted++
		warnings = append(warnings, left...)
	}
	return 200, map[string]any{"deleted": deleted, "message": deletionMessage(deleted, warnings)}, nil
}

func (s *Chats) DeleteHeadless(id string) error {
	item, ok := s.registry.Get(id)
	if !ok {
		return nil
	}
	if !item.IsClosed() {
		if err := s.registry.Close(id); err != nil {
			return err
		}
	}
	if _, _, err := s.Delete(item); err != nil {
		return err
	}
	return nil
}

// Retire preserves the finished run's workspace under the job chat before
// removing its separate journal and list entry.
func (s *Chats) Retire(runID, jobID string) error {
	run, runFound := s.registry.Get(runID)
	job, jobFound := s.registry.Get(jobID)
	if !runFound || !jobFound || run == job || run.Origin != "scheduled" || job.Origin != "scheduled" || run.IsRunning() {
		return fmt.Errorf("scheduled chat workspace unavailable")
	}
	from, fromScratch := run.WorkspaceLocation()
	to, toScratch := job.WorkspaceLocation()
	root, rootErr := filepath.EvalSymlinks(s.deps().Root)
	source, fromErr := filepath.EvalSymlinks(from)
	destination, toErr := filepath.EvalSymlinks(to)
	if err := errors.Join(rootErr, fromErr, toErr); err != nil {
		return err
	}
	if !fromScratch || !toScratch || source == root || destination == root ||
		!withinRoot(root, source) || !withinRoot(root, destination) ||
		withinRoot(source, destination) || withinRoot(destination, source) {
		return fmt.Errorf("scheduled workspaces must be separate scratch folders")
	}
	runMetadata, runErr := chatstore.ReadMetadata(source)
	jobMetadata, jobErr := chatstore.ReadMetadata(destination)
	if err := errors.Join(runErr, jobErr); err != nil {
		return err
	}
	if runMetadata.ID != runID || jobMetadata.ID != jobID {
		return fmt.Errorf("scheduled workspace identity changed")
	}
	files, err := os.Open(source)
	if err != nil {
		return err
	}
	names, readErr := files.Readdirnames(2)
	closeErr := files.Close()
	if readErr != nil && readErr != io.EOF {
		return readErr
	}
	if closeErr != nil {
		return closeErr
	}
	if len(names) == 1 && names[0] == chatstore.MetadataFile {
		return s.DeleteHeadless(runID)
	}
	folder, err := os.MkdirTemp(destination, "run-")
	if err != nil {
		return err
	}
	moved := filepath.Join(folder, "workspace")
	if err := os.Rename(source, moved); err != nil {
		_ = os.Remove(folder)
		return err
	}
	if err := s.DeleteHeadless(runID); err != nil {
		return errors.Join(err, os.Rename(moved, source))
	}
	// The folder is now run output inside the job workspace.
	if err := os.Remove(filepath.Join(moved, chatstore.MetadataFile)); err != nil && !os.IsNotExist(err) {
		log.Printf("scheduled workspace metadata cleanup: %v", err)
	}
	return nil
}
