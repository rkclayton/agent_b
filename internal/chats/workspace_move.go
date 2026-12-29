package chats

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"

	"harness/internal/chatstore"
	"harness/internal/session"
)

type workspaceMoveEntry struct {
	From     string      `json:"from"`
	To       string      `json:"to"`
	Size     int64       `json:"size"`
	Mode     fs.FileMode `json:"mode"`
	Modified int64       `json:"modified"`
}

type workspaceMoveResult struct {
	Name        string               `json:"name"`
	From        string               `json:"from"`
	To          string               `json:"to"`
	FromDefault bool                 `json:"from_default"`
	ToDefault   bool                 `json:"to_default"`
	Count       int                  `json:"count"`
	Bytes       int64                `json:"bytes"`
	Preview     []workspaceMoveEntry `json:"preview,omitempty"`
	Renames     []workspaceMoveEntry `json:"renames,omitempty"`
	Token       string               `json:"token,omitempty"`
	Same        bool                 `json:"same,omitempty"`
	Issue       string               `json:"issue,omitempty"`
	Locations   []string             `json:"locations,omitempty"`
}

func (s *Chats) workspaceMove(body TreeInput, paired bool) (int, any, error) {
	var result workspaceMoveResult
	store := s.Store()
	if store == nil {
		return 0, nil, actionError(false, 409, errors.New("Chat storage is unavailable."))
	}
	var project string
	sharedHome := ""
	if body.Workspace != "" {
		for _, entry := range s.registry.ListEntries() {
			if entry.Scratch && entry.ID == body.ID && s.sharedFolder(entry.Workspace, entry.ID) {
				sharedHome = entry.Workspace
			}
			if !entry.Scratch && chatstore.WorkspaceKey(entry.Workspace) == body.Workspace {
				project = entry.Workspace
			}
		}
		if project == "" {
			if paths, err := s.workspaceHeadings("", ""); err == nil {
				project = paths[body.Workspace]
			}
		}
		if project == "" {
			repositories, err := s.registry.Repositories()
			if err != nil {
				return 0, nil, actionError(false, 409, err)
			}
			for _, repo := range repositories {
				if chatstore.WorkspaceKey(repo.Path) == body.Workspace {
					project = repo.Path
					break
				}
			}
		}
		if project == "" {
			return 0, nil, actionError(false, 409, errors.New("The destination folder is no longer in the chat list."))
		}
		if issue := workspaceHeadingIssue(project); issue != "" {
			result.Issue = issue
			return 200, result, nil
		}
	}
	bind := body.Action == "workspace-bind"
	update := s.registry.WithIdleChatWorkspace
	if bind {
		update = s.registry.WithIdleDraftWorkspace
	}
	err := update(body.ID, func(chat session.ListEntry) (string, bool, error) {
		result.Name, result.From, result.To = chat.Label, chat.Workspace, project
		result.FromDefault, result.ToDefault = chat.Scratch, project == ""
		if chat.Scratch {
			result.From = "Default"
		}
		destination := project
		createHome := false
		if destination == "" {
			result.To = "Default"
			entry, found, err := store.Find(body.ID)
			if err != nil {
				return "", false, err
			}
			if found {
				destination = entry.Path
			} else {
				createHome = true
			}
		}
		if destination != "" && chatstore.WorkspaceKey(chat.Workspace) == chatstore.WorkspaceKey(destination) {
			result.Same = true
			return "", false, nil
		}
		if bind {
			if createHome {
				var err error
				destination, err = store.Create(chat.ID, chat.Label, chat.Created)
				if err != nil {
					return "", false, err
				}
			}
			return destination, project == "", nil
		}
		var destinationRoot *os.Root
		if !createHome {
			var err error
			destinationRoot, err = os.OpenRoot(destination)
			if err != nil {
				return "", false, err
			}
			defer destinationRoot.Close()
		}
		var entries []workspaceMoveEntry
		var sourceRoot *os.Root
		if chat.Scratch && project != "" {
			if sharedHome == chat.Workspace {
				return "", false, errors.New("Another chat uses this folder. Choose a separate folder for that chat first.")
			}
			entry, found, err := store.Find(body.ID)
			if err != nil {
				return "", false, err
			}
			if !found || filepath.Clean(entry.Path) != filepath.Clean(chat.Workspace) {
				return "", false, errors.New("The chat's own folder has changed.")
			}
			from, err := filepath.EvalSymlinks(chat.Workspace)
			if err != nil {
				return "", false, err
			}
			to, err := filepath.EvalSymlinks(destination)
			if err != nil {
				return "", false, err
			}
			if withinRoot(from, to) || withinRoot(to, from) {
				return "", false, errors.New("Choose a project outside the chat's own folder.")
			}
			sourceRoot, err = os.OpenRoot(from)
			if err != nil {
				return "", false, err
			}
			defer sourceRoot.Close()
			entries, err = describeWorkspaceMove(sourceRoot, destinationRoot)
			if err != nil {
				return "", false, err
			}
		}
		for _, entry := range entries {
			if entry.Mode.IsDir() {
				continue
			}
			result.Count++
			result.Bytes += entry.Size
			if len(result.Preview) < 4 {
				result.Preview = append(result.Preview, entry)
			}
			if entry.From != entry.To {
				result.Renames = append(result.Renames, entry)
			}
		}
		plan, err := json.Marshal([]any{chat.ID, chat.Workspace, chat.Scratch, destination, entries})
		if err != nil {
			return "", false, err
		}
		result.Token = fmt.Sprintf("%x", sha256.Sum256(plan))
		if body.Action == "workspace-move-preview" {
			return "", false, nil
		}
		if paired && result.Count > 0 && !body.Confirm {
			return "", false, nil
		}
		if !paired && body.Token != result.Token {
			return "", false, errors.New("The files or folder changed. Review the move again.")
		}
		if createHome {
			destination, err = store.Create(chat.ID, chat.Label, chat.Created)
			if err != nil {
				return "", false, err
			}
		}
		if len(entries) > 0 {
			result.Locations, err = applyWorkspaceMove(sourceRoot, destinationRoot, entries)
			if err != nil {
				result.Issue = err.Error()
				return "", false, nil
			}
		}
		return destination, project == "", nil
	})
	if paired {
		if errors.Is(err, session.ErrChatMoveBusy) || errors.Is(err, session.ErrChatMoveMissing) || errors.Is(err, session.ErrChatMoveScope) {
			return 0, nil, MoveError(err)
		}
		if err != nil {
			result.Issue = err.Error()
		}
		if result.Issue != "" {
			return 409, map[string]any{"error": "chat_move_failed", "reason": result.Issue, "locations": result.Locations}, nil
		}
		if result.Count > 0 && !body.Confirm && body.Action == "workspace-move" {
			return 409, map[string]any{"error": "move_confirm", "from": result.From, "to": result.To, "count": result.Count, "bytes": result.Bytes}, nil
		}
	}
	if errors.Is(err, session.ErrChatMoveBusy) {
		result.Issue = "Wait for this chat's run to finish."
	} else if err != nil && len(result.Locations) > 0 {
		result.Issue = err.Error()
	} else if err != nil {
		return 0, nil, actionError(false, 409, err)
	}
	if (bind || body.Action == "workspace-move") && result.Issue == "" {
		folder := body.Folder
		if !result.Same {
			if project != "" && !paired {
				if f, err := s.changeHeading(chatstore.WorkspaceKey(project), project); err != nil {
					log.Printf("chat folder list: could not keep the destination heading (%T)", err)
				} else {
					folder = f.labels[chatstore.WorkspaceKey(project)]
				}
			}
			s.folderPatch(map[string]any{"operation": "move", "session_id": body.ID, "folder": folder})
		}
		if paired {
			return 200, map[string]string{"folder": folder, "session_id": body.ID}, nil
		}
	}
	return 200, result, nil
}

func describeWorkspaceMove(source, destination *os.Root) ([]workspaceMoveEntry, error) {
	target, err := fs.ReadDir(destination.FS(), ".")
	if err != nil {
		return nil, err
	}
	used := make(map[string]bool, len(target))
	for _, entry := range target {
		used[strings.ToLower(entry.Name())] = true
	}
	children, err := fs.ReadDir(source.FS(), ".")
	if err != nil {
		return nil, err
	}
	for _, child := range children {
		used[strings.ToLower(child.Name())] = true
	}
	occupied := make(map[string]bool, len(target))
	for _, entry := range target {
		occupied[strings.ToLower(entry.Name())] = true
	}
	var moves []workspaceMoveEntry
	for _, child := range children {
		name := child.Name()
		if name == chatstore.MetadataFile || name == ".chat.json.tmp" || name == "attachments" || chatstore.AppOwnedFolder(name) {
			continue
		}
		mapped := name
		if occupied[strings.ToLower(name)] {
			ext := ""
			if !child.IsDir() {
				ext = filepath.Ext(name)
			}
			for number := 2; ; number++ {
				mapped = fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(name, ext), number, ext)
				if !used[strings.ToLower(mapped)] {
					break
				}
			}
		}
		used[strings.ToLower(mapped)] = true
		occupied[strings.ToLower(mapped)] = true
		err = fs.WalkDir(source.FS(), name, func(path string, child fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if chatstore.AppOwnedFolder(path) {
				if child.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			info, err := child.Info()
			if err != nil {
				return err
			}
			if !info.IsDir() && !info.Mode().IsRegular() {
				return fmt.Errorf("%s cannot be moved because it is not a regular file or directory", path)
			}
			moves = append(moves, workspaceMoveEntry{path, mapped + strings.TrimPrefix(path, name), info.Size(), info.Mode(), info.ModTime().UnixNano()})
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return moves, nil
}

func applyWorkspaceMove(source, destination *os.Root, entries []workspaceMoveEntry) ([]string, error) {
	var locations []string
	for index, entry := range entries {
		var err error
		keptCopy := false
		if entry.Mode.IsDir() {
			err = destination.Mkdir(entry.To, entry.Mode.Perm()|0700)
		} else {
			keptCopy, err = moveWorkspaceFile(source, destination, entry)
		}
		if err == nil && !entry.Mode.IsDir() {
			locations = append(locations, fmt.Sprintf("%s: %s", entry.From, filepath.Join(destination.Name(), entry.To)))
		}
		if err != nil {
			for _, remaining := range entries[index:] {
				if !remaining.Mode.IsDir() {
					location := filepath.Join(source.Name(), remaining.From)
					if _, statErr := source.Lstat(remaining.From); statErr != nil {
						locations = append(locations, fmt.Sprintf("%s: could not verify %s (%v)", remaining.From, location, statErr))
					} else {
						locations = append(locations, fmt.Sprintf("%s: %s", remaining.From, location))
					}
				}
			}
			if keptCopy {
				locations = append(locations, fmt.Sprintf("%s: destination copy remains at %s", entry.From, filepath.Join(destination.Name(), entry.To)))
			}
			return locations, fmt.Errorf("%s: %w", entry.From, err)
		}
	}
	return locations, nil
}

func moveWorkspaceFile(source, destination *os.Root, entry workspaceMoveEntry) (bool, error) {
	input, err := source.Open(entry.From)
	if err != nil {
		return false, err
	}
	info, err := input.Stat()
	if err != nil || info.Size() != entry.Size || info.Mode() != entry.Mode || info.ModTime().UnixNano() != entry.Modified {
		_ = input.Close()
		return false, errors.New("the source file changed")
	}
	output, err := destination.OpenFile(entry.To, os.O_CREATE|os.O_EXCL|os.O_WRONLY, entry.Mode.Perm())
	if err != nil {
		_ = input.Close()
		return false, err
	}
	_, copyErr := io.CopyN(output, input, entry.Size)
	err = errors.Join(copyErr, output.Sync(), output.Close(), input.Close())
	if err != nil {
		removeErr := destination.Remove(entry.To)
		return removeErr != nil, errors.Join(err, removeErr)
	}
	current, err := source.Lstat(entry.From)
	if err != nil || !os.SameFile(info, current) || current.Size() != entry.Size || current.ModTime().UnixNano() != entry.Modified {
		return true, errors.New("the source file changed while it was copied")
	}
	if err := source.Remove(entry.From); err != nil {
		return true, err
	}
	return false, nil
}
