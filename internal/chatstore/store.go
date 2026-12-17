package chatstore

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

const MetadataFile = "chat.json"

var (
	ErrChatFolder   = errors.New("chat folder is invalid or missing")
	ErrChatNotFound = errors.New("chat not found")
)

// Windows readers can hold the replacement target open; writers also share a
// temporary filename. One lock bounds coordination without a per-chat lock map.
var metadataIO sync.RWMutex

type Metadata struct {
	ID              string    `json:"id"`
	Created         time.Time `json:"created"`
	Label           string    `json:"label"`
	Origin          string    `json:"origin,omitempty"`
	Owner           string    `json:"owner,omitempty"`
	MirrorSeq       int       `json:"mirror_seq,omitempty"`
	MirrorHashes    []string  `json:"mirror_hashes,omitempty"`
	LastActivity    time.Time `json:"last_activity,omitempty"`
	Notify          string    `json:"notify,omitempty"`
	LastUserMessage time.Time `json:"last_user_message,omitempty"`
	Pinned          bool      `json:"pinned,omitempty"`
	ArchivedAt      time.Time `json:"archived_at,omitempty"`
	Live            bool      `json:"live,omitempty"`
	Pending         bool      `json:"pending,omitempty"`
}

type NoticeState struct {
	Notify          string
	LastUserMessage time.Time
}

type Entry struct {
	Path     string   `json:"path"`
	Metadata Metadata `json:"chat"`
}

type Store struct {
	root string
	mu   sync.Mutex
}

func New(root string) *Store  { return &Store{root: filepath.Clean(root)} }
func (s *Store) Root() string { return s.root }
func (s *Store) Create(id, label string, created time.Time) (string, error) {
	if id == "" {
		return "", fmt.Errorf("chat id is empty")
	}
	if err := os.MkdirAll(s.root, 0o700); err != nil {
		return "", err
	}
	return createChatAt(s.root, Metadata{ID: id, Created: created.UTC(), Label: label})
}

func (s *Store) CreateInFolder(id, label, folder string, created time.Time) (string, error) {
	parent, err := s.ExistingFolder(folder)
	if err != nil {
		return "", err
	}
	return createChatAt(parent, Metadata{ID: id, Created: created.UTC(), Label: label})
}

func createChatAt(parent string, metadata Metadata) (string, error) {
	if metadata.ID == "" {
		return "", fmt.Errorf("chat id is empty")
	}
	for {
		name, err := availableChatName(parent, metadata.Label)
		if err != nil {
			return "", err
		}
		path := filepath.Join(parent, name)
		if err := os.Mkdir(path, 0o700); os.IsExist(err) {
			continue
		} else if err != nil {
			return "", err
		}
		if err := WriteMetadata(path, metadata); err != nil {
			_ = os.Remove(path)
			return "", err
		}
		return path, nil
	}
}

// ExistingFolder resolves a slash-delimited chat list folder selected by a
// paired client. Chat homes and app storage do not belong in that picker.
func (s *Store) ExistingFolder(relative string) (string, error) {
	if relative == "" {
		return s.root, nil
	}
	if len(relative) > 512 || relative == "." || !fs.ValidPath(relative) || strings.ContainsAny(relative, "\\:\x00\r\n") || AppOwnedFolder(strings.ToLower(relative)) {
		return "", ErrChatFolder
	}
	parts := strings.Split(relative, "/")
	if len(parts) > 32 {
		return "", ErrChatFolder
	}
	path := s.root
	for _, name := range parts {
		if !filepath.IsLocal(name) || strings.HasSuffix(name, " ") || strings.HasSuffix(name, ".") {
			return "", ErrChatFolder
		}
		path = filepath.Join(path, name)
		info, err := os.Lstat(path)
		if err != nil || !info.IsDir() || info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			return "", ErrChatFolder
		}
		if _, err = os.Lstat(filepath.Join(path, MetadataFile)); !os.IsNotExist(err) {
			return "", ErrChatFolder
		}
	}
	return path, nil
}

func WriteMetadata(path string, metadata Metadata) error {
	content, err := json.MarshalIndent(metadata, "", "  ")
	if err != nil {
		return err
	}
	content = append(content, '\n')
	metadataIO.Lock()
	defer metadataIO.Unlock()
	temporary := filepath.Join(path, ".chat.json.tmp")
	if err := os.WriteFile(temporary, content, 0o600); err != nil {
		return err
	}
	if err := os.Rename(temporary, filepath.Join(path, MetadataFile)); err != nil {
		_ = os.Remove(temporary)
		return err
	}
	return nil
}

func ReadMetadata(path string) (Metadata, error) {
	metadataIO.RLock()
	content, err := os.ReadFile(filepath.Join(path, MetadataFile))
	metadataIO.RUnlock()
	if err != nil {
		return Metadata{}, err
	}
	var metadata Metadata
	if err := json.Unmarshal(content, &metadata); err != nil {
		return Metadata{}, err
	}
	if metadata.ID == "" || metadata.Created.IsZero() {
		return Metadata{}, fmt.Errorf("chat.json is missing id or created")
	}
	return metadata, nil
}

func (s *Store) Find(id string) (Entry, bool, error) {
	var found Entry
	err := filepath.WalkDir(s.root, func(path string, item fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if !item.IsDir() || path == s.root {
			return nil
		}
		metadata, err := ReadMetadata(path)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return nil
		}
		if metadata.ID != id {
			return filepath.SkipDir
		}
		if found.Path != "" {
			return fmt.Errorf("duplicate chat id %q", id)
		}
		found = Entry{Path: path, Metadata: metadata}
		return filepath.SkipDir
	})
	if os.IsNotExist(err) {
		return Entry{}, false, nil
	}
	if err != nil {
		return Entry{}, false, err
	}
	return found, found.Path != "", nil
}

// Migrate moves one legacy scratch directory into the visible tree. The old
// path is the marker: once it is absent and chat.json is found, the move is done.
func (s *Store) Migrate(legacy, id, label string, created time.Time) (string, bool, error) {
	entry, found, err := s.Find(id)
	if err != nil && strings.Contains(err.Error(), "duplicate chat id") {
		entries, scanErr := s.Scan()
		if scanErr != nil {
			return "", false, scanErr
		}
		matches := make([]Entry, 0, 2)
		for _, candidate := range entries {
			if candidate.Metadata.ID == id {
				matches = append(matches, candidate)
			}
		}
		sort.Slice(matches, func(i, j int) bool {
			if matches[i].Metadata.Created.Equal(matches[j].Metadata.Created) {
				return matches[i].Path < matches[j].Path
			}
			return matches[i].Metadata.Created.Before(matches[j].Metadata.Created)
		})
		if len(matches) > 0 {
			entry, found, err = matches[0], true, nil
			log.Printf("duplicate chat id %s: restored %q; %d copies remain on disk", id, entry.Metadata.Label, len(matches))
		}
	}
	if err != nil {
		return "", false, err
	} else if found {
		if _, legacyErr := os.Lstat(legacy); legacyErr == nil {
			return "", false, fmt.Errorf("chat %s exists at both %s and %s", id, legacy, entry.Path)
		} else if !os.IsNotExist(legacyErr) {
			return "", false, legacyErr
		}
		return entry.Path, false, nil
	}
	info, err := os.Lstat(legacy)
	if err != nil {
		return "", false, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", false, fmt.Errorf("legacy chat path is not a directory: %s", legacy)
	}
	if err := os.MkdirAll(s.root, 0o700); err != nil {
		return "", false, err
	}
	for {
		name, err := AvailableName(s.root, label)
		if err != nil {
			return "", false, err
		}
		destination := filepath.Join(s.root, name)
		if err := os.Rename(legacy, destination); os.IsExist(err) {
			continue
		} else if err != nil {
			return "", false, err
		}
		if err := WriteMetadata(destination, Metadata{ID: id, Created: created.UTC(), Label: label}); err != nil {
			return "", false, errors.Join(err, os.Rename(destination, legacy))
		}
		return destination, true, nil
	}
}

func (s *Store) folder(relative string) (string, error) {
	relative = filepath.Clean(relative)
	if relative == "." {
		return s.root, nil
	}
	if filepath.IsAbs(relative) || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("folder is outside chats")
	}
	return filepath.Join(s.root, relative), nil
}

func (s *Store) AddFolder(parent, name string) (string, error) {
	path, err := s.folder(parent)
	if err != nil {
		return "", err
	}
	name, err = AvailableName(path, name)
	if err != nil {
		return "", err
	}
	path = filepath.Join(path, name)
	return path, os.Mkdir(path, 0o700)
}

func (s *Store) RenameFolder(relative, name string) (string, error) {
	path, err := s.folder(relative)
	if err != nil || path == s.root {
		return "", errors.Join(err, fmt.Errorf("cannot rename chats root"))
	}
	name, err = AvailableName(filepath.Dir(path), name)
	if err != nil {
		return "", err
	}
	destination := filepath.Join(filepath.Dir(path), name)
	return destination, os.Rename(path, destination)
}

func (s *Store) DeleteFolder(relative string) error {
	path, err := s.folder(relative)
	if err != nil {
		return err
	}
	if path == s.root {
		return fmt.Errorf("cannot delete chats root")
	}
	if err := os.Remove(path); err != nil {
		return fmt.Errorf("folder must be empty: %w", err)
	}
	return nil
}

func (s *Store) Move(id, folder string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, found, err := s.Find(id)
	if err != nil || !found {
		return "", errors.Join(err, ErrChatNotFound)
	}
	parent, err := s.folder(folder)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(parent)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("folder not found")
	}
	if previous, err := os.Stat(filepath.Dir(entry.Path)); err == nil && os.SameFile(info, previous) {
		return entry.Path, nil
	}
	name, err := AvailableName(parent, filepath.Base(entry.Path))
	if err != nil {
		return "", err
	}
	destination := filepath.Join(parent, name)
	return destination, renameChat(entry.Path, destination, os.Rename)
}

func renameChat(source, destination string, rename func(string, string) error) error {
	deadline := time.Now().Add(500 * time.Millisecond)
	for {
		err := rename(source, destination)
		if err == nil || !errors.Is(err, fs.ErrPermission) || time.Now().After(deadline) {
			return err
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func (s *Store) NoticeStates() (map[string]NoticeState, error) {
	entries, err := s.Scan()
	states := make(map[string]NoticeState, len(entries))
	for _, entry := range entries {
		mode := entry.Metadata.Notify
		if mode == "" {
			mode = "auto"
		}
		states[entry.Metadata.ID] = NoticeState{Notify: mode, LastUserMessage: entry.Metadata.LastUserMessage}
	}
	return states, err
}

func (s *Store) SetNotice(id, mode string, when time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, found, err := s.Find(id)
	if err != nil || !found {
		return errors.Join(err, fmt.Errorf("chat not found"))
	}
	if mode != "" {
		entry.Metadata.Notify = mode
	}
	if !when.IsZero() {
		entry.Metadata.LastUserMessage = when.UTC()
	}
	return WriteMetadata(entry.Path, entry.Metadata)
}

func (s *Store) SetPinned(id string, pinned bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, found, err := s.Find(id)
	if err != nil || !found {
		return errors.Join(err, fmt.Errorf("chat not found"))
	}
	entry.Metadata.Pinned = pinned
	return WriteMetadata(entry.Path, entry.Metadata)
}

func (s *Store) SetArchived(id string, archived bool) error {
	_, err := s.SetArchivedPath(id, archived)
	return err
}

// rules: Archive external chats
func (s *Store) SetArchivedPath(id string, archived bool, external ...Metadata) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, found, err := s.Find(id)
	if err == nil && !found && archived && len(external) == 1 && external[0].ID == id {
		metadata := external[0]
		metadata.ArchivedAt = time.Now().UTC()
		return createChatAt(s.root, metadata)
	}
	if err != nil || !found {
		return "", errors.Join(err, fmt.Errorf("chat not found"))
	}
	entry.Metadata.ArchivedAt = time.Time{}
	if archived {
		entry.Metadata.ArchivedAt = time.Now().UTC()
	}
	return entry.Path, WriteMetadata(entry.Path, entry.Metadata)
}

func (s *Store) Rename(id, label string) (string, error) {
	entry, found, err := s.Find(id)
	if err != nil || !found {
		return "", errors.Join(err, fmt.Errorf("chat not found"))
	}
	name, err := availableChatName(filepath.Dir(entry.Path), label)
	if err != nil {
		return "", err
	}
	destination := filepath.Join(filepath.Dir(entry.Path), name)
	if err := os.Rename(entry.Path, destination); err != nil {
		return "", err
	}
	entry.Metadata.Label = label
	if err := WriteMetadata(destination, entry.Metadata); err != nil {
		return "", errors.Join(err, os.Rename(destination, entry.Path))
	}
	return destination, nil
}

type CleanupResult struct {
	Removed   int
	Kept, IDs []string
	Deferred  []string
	Protected []string
}

const deletionPrefix = ".delete-chat-"

func (s *Store) HasPendingDeletions() (bool, error) {
	paths, err := filepath.Glob(filepath.Join(s.root, deletionPrefix+"*"))
	return len(paths) > 0, err
}

type pendingFolderDeletion struct {
	Folder  string    `json:"folder"`
	ID      string    `json:"id"`
	Created time.Time `json:"created"`
}

// PrepareFolderDeletion records the folder identity before its journal is
// removed. The caller runs the returned cleanup only after deleting the record.
func (s *Store) PrepareFolderDeletion(workspace, id string, created time.Time) (func() error, error) {
	relative, err := filepath.Rel(s.root, workspace)
	if err != nil {
		return nil, err
	}
	path, err := s.deletionPath(relative)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	meta, err := ReadMetadata(path)
	if err == nil {
		if meta.ID != id {
			return nil, fmt.Errorf("folder belongs to another chat")
		}
		created = meta.Created
	}
	pending := pendingFolderDeletion{Folder: relative, ID: id, Created: created}
	data, err := json.Marshal(pending)
	if err != nil {
		return nil, err
	}
	marker := filepath.Join(s.root, fmt.Sprintf("%s%x", deletionPrefix, sha256.Sum256([]byte(relative))))
	finish := func() error { return s.finishFolderDeletion(marker, pending) }
	record, err := os.OpenFile(marker, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if os.IsExist(err) {
		if existing, readErr := os.ReadFile(marker); readErr == nil && bytes.Equal(existing, data) {
			return finish, nil
		}
	}
	if err != nil {
		return nil, err
	}
	_, writeErr := record.Write(data)
	if err := errors.Join(writeErr, record.Sync(), record.Close()); err != nil {
		_ = os.Remove(marker)
		return nil, err
	}
	return finish, nil
}

func (s *Store) deletionPath(relative string) (string, error) {
	if relative == "." || !filepath.IsLocal(relative) {
		return "", fmt.Errorf("folder is outside the chats root")
	}
	root, err := filepath.EvalSymlinks(s.root)
	if err != nil {
		return "", err
	}
	path := filepath.Join(root, relative)
	actual, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	if filepath.Clean(path) != filepath.Clean(actual) {
		return "", fmt.Errorf("folder resolves to another location")
	}
	return path, nil
}

func (s *Store) finishFolderDeletion(marker string, pending pendingFolderDeletion) error {
	path, err := s.deletionPath(pending.Folder)
	if os.IsNotExist(err) {
		return os.Remove(marker)
	}
	if err != nil {
		return err
	}
	meta, err := ReadMetadata(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if err == nil && (meta.ID != pending.ID || !meta.Created.Equal(pending.Created) && !meta.Created.Truncate(time.Second).Equal(pending.Created)) {
		return fmt.Errorf("folder identity changed")
	}
	if err == nil {
		entries, readErr := os.ReadDir(path)
		if readErr != nil {
			return readErr
		}
		for _, entry := range entries {
			if entry.Name() != MetadataFile {
				err = errors.Join(err, os.RemoveAll(filepath.Join(path, entry.Name())))
			}
		}
		if err != nil {
			return err
		}
		if err := os.Remove(filepath.Join(path, MetadataFile)); err != nil {
			return err
		}
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return os.Remove(marker)
}

func (s *Store) retryFolderDeletions(journals map[string]bool, protected func(string) (bool, error)) (CleanupResult, error) {
	result := CleanupResult{}
	files, err := os.ReadDir(s.root)
	if os.IsNotExist(err) {
		return result, nil
	}
	if err != nil {
		return result, err
	}
	for _, file := range files {
		if !file.Type().IsRegular() || !strings.HasPrefix(file.Name(), deletionPrefix) {
			continue
		}
		marker := filepath.Join(s.root, file.Name())
		body, err := os.ReadFile(marker)
		var pending pendingFolderDeletion
		if err != nil || json.Unmarshal(body, &pending) != nil || pending.ID == "" || journals[pending.ID] {
			continue
		}
		result.IDs = append(result.IDs, pending.ID)
		if protected != nil {
			path, pathErr := s.deletionPath(pending.Folder)
			if pathErr == nil {
				shared, checkErr := protected(path)
				if checkErr != nil {
					result.Deferred = append(result.Deferred, pending.Folder)
					continue
				}
				if shared {
					_ = os.Remove(marker)
					result.Protected = append(result.Protected, pending.Folder)
					continue
				}
			}
		}
		if err := s.finishFolderDeletion(marker, pending); err != nil {
			result.Deferred = append(result.Deferred, pending.Folder)
		} else {
			result.Removed++
		}
	}
	return result, nil
}

// Cleanup reconciles chat folders with retained journals once at startup.
// Unmarked folders without a journal predate recorded deletion and are kept.
func (s *Store) Cleanup(journals map[string]bool, protect ...func(string) (bool, error)) (CleanupResult, error) {
	var protected func(string) (bool, error)
	if len(protect) > 0 {
		protected = protect[0]
	}
	result, err := s.retryFolderDeletions(journals, protected)
	if err != nil {
		return result, err
	}
	entries, err := s.Scan()
	if err != nil {
		return CleanupResult{}, err
	}
	byID, ids := map[string][]Entry{}, map[string]bool{}
	for _, id := range result.IDs {
		ids[id] = true
	}
	result.IDs = nil
	for id := range journals {
		ids[id] = true
	}
	for _, entry := range entries {
		byID[entry.Metadata.ID] = append(byID[entry.Metadata.ID], entry)
		ids[entry.Metadata.ID] = true
	}
	for id, matches := range byID {
		sort.Slice(matches, func(i, j int) bool {
			if matches[i].Metadata.Created.Equal(matches[j].Metadata.Created) {
				return matches[i].Path < matches[j].Path
			}
			return matches[i].Metadata.Created.Before(matches[j].Metadata.Created)
		})
		keep := 0
		if journals[id] {
			keep = 1
		}
		for _, entry := range matches[keep:] {
			relative, _ := filepath.Rel(s.root, entry.Path)
			if slices.Contains(result.Deferred, relative) || slices.Contains(result.Protected, relative) {
				continue
			}
			if !journals[id] {
				result.Kept = append(result.Kept, entry.Path)
				continue
			}
			owned, checkErr := appOwnedChatFolder(entry.Path)
			if checkErr != nil {
				return result, checkErr
			}
			if !owned {
				result.Kept = append(result.Kept, entry.Path)
				continue
			}
			if protected != nil {
				shared, checkErr := protected(entry.Path)
				if checkErr != nil || shared {
					result.Protected = append(result.Protected, relative)
					continue
				}
			}
			if err := os.RemoveAll(entry.Path); err != nil {
				return result, err
			}
			result.Removed++
		}
	}
	for id := range ids {
		result.IDs = append(result.IDs, id)
	}
	sort.Strings(result.Kept)
	sort.Strings(result.IDs)
	return result, nil
}

func appOwnedChatFolder(root string) (bool, error) {
	owned := true
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return relErr
		}
		if rel == "." {
			return nil
		}
		inAttachments := rel == "attachments" || strings.HasPrefix(rel, "attachments"+string(filepath.Separator))
		if entry.Type()&os.ModeSymlink != 0 || (!inAttachments && rel != MetadataFile && rel != ".chat.json.tmp") {
			owned = false
			if entry.IsDir() {
				return filepath.SkipDir
			}
		}
		return nil
	})
	return owned, err
}

// NoteActivity writes one small metadata record only at run/card boundaries;
// streamed tokens never reach this path.
func (s *Store) NoteActivity(id string, now time.Time, live, pending *bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, found, err := s.Find(id)
	if err != nil || !found {
		return err
	}
	entry.Metadata.LastActivity = now.UTC()
	if live != nil {
		entry.Metadata.Live = *live
	}
	if pending != nil {
		entry.Metadata.Pending = *pending
	}
	return WriteMetadata(entry.Path, entry.Metadata)
}

// ToolResultsFolder is where each chat's saved tool results live, directly
// under the chat store root (events.Writers.ToolResultDirectory).
// SavedToolResultsFolder is the same store inside a working folder
// (session.SavedToolResultDir). Both are app-owned storage, never a chat
// folder a person made.
const (
	ToolResultsFolder      = "tool-results"
	SavedToolResultsFolder = ".agentb-tool-results"
)

// AppOwnedFolder reports whether relative (a slash path under the chat store
// root) is app-owned storage: the root's tool-results folder or a
// .agentb-tool-results folder at any depth, and everything beneath either.
// A person's folder that merely has "tool-results" in its name is not.
func AppOwnedFolder(relative string) bool {
	parts := strings.Split(filepath.ToSlash(relative), "/")
	if len(parts) > 0 && parts[0] == ToolResultsFolder {
		return true
	}
	for _, part := range parts {
		if part == SavedToolResultsFolder {
			return true
		}
	}
	return false
}
