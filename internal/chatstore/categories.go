package chatstore

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
)

// Categories are the chat list's organization (item 346): user-named groups,
// Pinned among them. They are metadata only — a chat's files, transcript and
// working folder never move. A chat is in a category through its working
// folder's assignment (the workspace), or by its own assignment; leaving an
// inherited category is remembered for that chat as an exception.
const (
	PinnedCategory = "pinned"
	categoriesFile = ".agentb-categories.json"
)

type Category struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type chatMembership struct {
	In  []string `json:"in,omitempty"`  // categories the chat is in by its own assignment
	Out []string `json:"out,omitempty"` // inherited categories it was moved out of
}

type categoryFile struct {
	Version    int                       `json:"version"`
	Categories []Category                `json:"categories"`
	Workspaces map[string][]string       `json:"workspaces,omitempty"` // workspace key → categories
	Chats      map[string]chatMembership `json:"chats,omitempty"`
	Migrated   bool                      `json:"migrated,omitempty"`
}

// Categories is the store's category metadata.
type Categories struct {
	path string
}

func (s *Store) Categories() *Categories {
	return &Categories{path: filepath.Join(s.root, categoriesFile)}
}

// WorkspaceKey is a working folder's stable identity: its cleaned absolute
// path, case-folded on Windows. Two folders with the same name in different
// places have different keys.
func WorkspaceKey(path string) string {
	if strings.TrimSpace(path) == "" {
		return ""
	}
	clean := filepath.Clean(path)
	if runtime.GOOS == "windows" {
		clean = strings.ToLower(clean)
	}
	return filepath.ToSlash(clean)
}

var categoryLocks sync.Map

func (c *Categories) lock() func() {
	value, _ := categoryLocks.LoadOrStore(c.path, &sync.Mutex{})
	mu := value.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

func (c *Categories) read() (categoryFile, error) {
	file := categoryFile{Version: 1}
	raw, err := os.ReadFile(c.path)
	if errors.Is(err, os.ErrNotExist) {
		return file, nil
	}
	if err != nil {
		return file, err
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		return categoryFile{Version: 1}, fmt.Errorf("the category list could not be read: %w", err)
	}
	return file, nil
}

func (c *Categories) write(file categoryFile) error {
	file.Version = 1
	raw, err := json.MarshalIndent(file, "", " ")
	if err != nil {
		return err
	}
	temp := c.path + ".tmp"
	if err := os.WriteFile(temp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(temp, c.path)
}

func (f *categoryFile) find(id string) *Category {
	for index := range f.Categories {
		if f.Categories[index].ID == id {
			return &f.Categories[index]
		}
	}
	return nil
}

func (f *categoryFile) ensurePinned() {
	if f.find(PinnedCategory) == nil {
		f.Categories = append([]Category{{ID: PinnedCategory, Name: "Pinned"}}, f.Categories...)
	}
}

func newCategoryID() string {
	buffer := make([]byte, 6)
	_, _ = rand.Read(buffer)
	return hex.EncodeToString(buffer)
}

func add(list []string, value string) []string {
	for _, item := range list {
		if item == value {
			return list
		}
	}
	return append(list, value)
}

func remove(list []string, value string) []string {
	out := list[:0:0]
	for _, item := range list {
		if item != value {
			out = append(out, item)
		}
	}
	return out
}

func contains(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

// MigrateLegacy turns, once, each pinned chat into a Pinned member and each chat
// in a person's own chat-list folder into a member of a category named for that
// folder (nested folders keep their whole path, "Work / Clients"). App-owned
// storage is skipped. Nothing is moved or deleted.
func (c *Categories) MigrateLegacy(entries []Entry, root string) error {
	defer c.lock()()
	file, err := c.read()
	if err != nil || file.Migrated {
		return err
	}
	file.ensurePinned()
	byName := map[string]string{}
	for _, category := range file.Categories {
		byName[category.Name] = category.ID
	}
	if file.Chats == nil {
		file.Chats = map[string]chatMembership{}
	}
	for _, entry := range entries {
		member := file.Chats[entry.Metadata.ID]
		if entry.Metadata.Pinned {
			member.In = add(member.In, PinnedCategory)
		}
		rel, err := filepath.Rel(root, filepath.Dir(entry.Path))
		if err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
			if owned, _ := appOwnedChatFolder(filepath.Join(root, rel)); !owned && !AppOwnedFolder(filepath.ToSlash(rel)) {
				name := strings.Join(strings.Split(filepath.ToSlash(rel), "/"), " / ")
				id, ok := byName[name]
				if !ok {
					id = newCategoryID()
					byName[name] = id
					file.Categories = append(file.Categories, Category{ID: id, Name: name})
				}
				member.In = add(member.In, id)
			}
		}
		if len(member.In) > 0 {
			file.Chats[entry.Metadata.ID] = member
		}
	}
	file.Migrated = true
	return c.write(file)
}

// CategoryView is what the chat list draws: every category, and each chat's
// effective memberships.
type CategoryView struct {
	Categories  []Category          `json:"categories"`
	Memberships map[string][]string `json:"memberships"`
	Workspaces  map[string][]string `json:"workspaces"`
	Exceptions  map[string][]string `json:"exceptions"`
}

// View resolves memberships for chats given each chat's workspace key ("" for a
// chat in its own folder): the workspace's categories without the chat's
// exceptions, plus the chat's own.
func (c *Categories) View(workspaces map[string]string) (CategoryView, error) {
	defer c.lock()()
	file, err := c.read()
	if err != nil {
		return CategoryView{}, err
	}
	file.ensurePinned()
	view := CategoryView{Categories: file.Categories, Memberships: map[string][]string{}, Workspaces: map[string][]string{}, Exceptions: map[string][]string{}}
	for key, categories := range file.Workspaces {
		view.Workspaces[key] = append([]string(nil), categories...)
	}
	for chatID, key := range workspaces {
		member := file.Chats[chatID]
		var in []string
		if key != "" {
			for _, category := range file.Workspaces[key] {
				if !contains(member.Out, category) && file.find(category) != nil {
					in = add(in, category)
				}
			}
		}
		for _, category := range member.In {
			if file.find(category) != nil {
				in = add(in, category)
			}
		}
		sort.Strings(in)
		if len(in) > 0 {
			view.Memberships[chatID] = in
		}
		if len(member.Out) > 0 {
			view.Exceptions[chatID] = append([]string(nil), member.Out...)
		}
	}
	return view, nil
}

// Create makes a user category and returns its id.
func (c *Categories) Create(name string) (string, error) {
	defer c.lock()()
	file, err := c.read()
	if err != nil {
		return "", err
	}
	return c.createLocked(&file, name)
}

func (c *Categories) createLocked(file *categoryFile, name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 80 {
		return "", errors.New("a category needs a name of up to 80 characters")
	}
	file.ensurePinned()
	for _, category := range file.Categories {
		if strings.EqualFold(category.Name, name) {
			return category.ID, nil
		}
	}
	id := newCategoryID()
	file.Categories = append(file.Categories, Category{ID: id, Name: name})
	return id, c.write(*file)
}

// Rename names a user category anew; Pinned keeps its name.
func (c *Categories) Rename(id, name string) error {
	defer c.lock()()
	file, err := c.read()
	if err != nil {
		return err
	}
	name = strings.TrimSpace(name)
	category := file.find(id)
	switch {
	case category == nil:
		return errors.New("no such category")
	case id == PinnedCategory:
		return errors.New("Pinned keeps its name")
	case name == "" || len(name) > 80:
		return errors.New("a category needs a name of up to 80 characters")
	}
	category.Name = name
	return c.write(file)
}

// Delete removes a category and every membership in it; no chat is touched.
func (c *Categories) Delete(id string) error {
	defer c.lock()()
	file, err := c.read()
	if err != nil {
		return err
	}
	if id == PinnedCategory {
		return errors.New("Pinned is kept; it shows only while it holds chats")
	}
	if file.find(id) == nil {
		return errors.New("no such category")
	}
	kept := file.Categories[:0:0]
	for _, category := range file.Categories {
		if category.ID != id {
			kept = append(kept, category)
		}
	}
	file.Categories = kept
	for key, list := range file.Workspaces {
		if list = remove(list, id); len(list) == 0 {
			delete(file.Workspaces, key)
		} else {
			file.Workspaces[key] = list
		}
	}
	for chat, member := range file.Chats {
		member.In, member.Out = remove(member.In, id), remove(member.Out, id)
		if len(member.In)+len(member.Out) == 0 {
			delete(file.Chats, chat)
		} else {
			file.Chats[chat] = member
		}
	}
	return c.write(file)
}

// Assignment is one category action: a chat or a workspace goes into a
// category (by id, or a new one by name), out of one, or from one to another.
type Assignment struct {
	Chat      string // a chat id, or
	Workspace string // a workspace key
	From      string // the category it moves out of ("" for an add)
	To        string // the category it goes into ("" for a removal)
	NewName   string // creates the destination category by this name
	// ChatWorkspace is the chat's workspace key; leaving a category the chat
	// holds through it is remembered as that chat's exception.
	ChatWorkspace string
}

// Assign applies one assignment as a single write. Creating a category and
// assigning to it are one action.
func (c *Categories) Assign(a Assignment) (string, error) {
	defer c.lock()()
	file, err := c.read()
	if err != nil {
		return "", err
	}
	file.ensurePinned()
	if (a.Chat == "") == (a.Workspace == "") {
		return "", errors.New("name a chat or a working folder")
	}
	to := a.To
	if strings.TrimSpace(a.NewName) != "" {
		id, err := c.createLocked(&file, a.NewName)
		if err != nil {
			return "", err
		}
		to = id
		if file, err = c.read(); err != nil {
			return "", err
		}
	}
	for _, id := range []string{a.From, to} {
		if id != "" && file.find(id) == nil {
			return "", errors.New("no such category")
		}
	}
	if file.Workspaces == nil {
		file.Workspaces = map[string][]string{}
	}
	if file.Chats == nil {
		file.Chats = map[string]chatMembership{}
	}
	if a.Workspace != "" {
		list := file.Workspaces[a.Workspace]
		if a.From != "" {
			list = remove(list, a.From)
		}
		if to != "" {
			list = add(list, to)
		}
		if len(list) == 0 {
			delete(file.Workspaces, a.Workspace)
		} else {
			file.Workspaces[a.Workspace] = list
		}
		return to, c.write(file)
	}
	member := file.Chats[a.Chat]
	if a.From != "" {
		member.In = remove(member.In, a.From)
		if a.ChatWorkspace != "" && contains(file.Workspaces[a.ChatWorkspace], a.From) {
			member.Out = add(member.Out, a.From)
		}
	}
	if to != "" {
		member.In = add(member.In, to)
		member.Out = remove(member.Out, to)
	}
	if len(member.In)+len(member.Out) == 0 {
		delete(file.Chats, a.Chat)
	} else {
		file.Chats[a.Chat] = member
	}
	return to, c.write(file)
}

// Prune drops the own memberships of chats that no longer exist, so the file
// stays bounded by the chats there are. It writes only when one was dropped.
func (c *Categories) Prune(existing map[string]bool) error {
	defer c.lock()()
	file, err := c.read()
	if err != nil {
		return err
	}
	dropped := false
	for id := range file.Chats {
		if !existing[id] {
			delete(file.Chats, id)
			dropped = true
		}
	}
	if !dropped {
		return nil
	}
	return c.write(file)
}
