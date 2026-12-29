package memory

import (
	"bufio"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type SettingsRecord struct {
	Name          string    `json:"name"`
	Date          time.Time `json:"date"`
	Reference     string    `json:"reference"`
	Text          string    `json:"text,omitempty"`
	Issue         string    `json:"issue,omitempty"`
	More          bool      `json:"more,omitempty"`
	UserRequested bool      `json:"user_requested,omitempty"`
}

func (m *Manager) settingsRecordDirs(agentID string) []string {
	owner := m.ownerDir(agentID)
	if owner == "" {
		return nil
	}
	return []string{filepath.Join(owner, "records"), filepath.Join(owner, "notes.md.records")}
}

func settingsRecordPrefix(dir string) string { return "record." + factDigest(dir) + "." }

func (m *Manager) openSettingsRecordDir(dir string) (*os.Root, error) {
	actual, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, err
	}
	root, err := filepath.EvalSymlinks(m.Dir())
	if err != nil {
		return nil, err
	}
	relative, err := filepath.Rel(m.Dir(), dir)
	if err != nil || !filepath.IsLocal(relative) || filepath.Clean(actual) != filepath.Join(root, relative) {
		return nil, fs.ErrPermission
	}
	return os.OpenRoot(actual)
}

// Settings only lists records owned by the selected agent. The shared recall
// layers are not a source of private records.
func (m *Manager) SettingsRecords(agentID string, bodies bool) (int, []SettingsRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var rows []SettingsRecord
	var readErr error
	count := 0
	for _, dir := range m.settingsRecordDirs(agentID) {
		root, err := m.openSettingsRecordDir(dir)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			readErr = errors.Join(readErr, err)
			continue
		}
		entries, err := fs.ReadDir(root.FS(), ".")
		if err != nil {
			root.Close()
			readErr = errors.Join(readErr, err)
			continue
		}
		for _, entry := range entries {
			name := entry.Name()
			if !entry.Type().IsRegular() || !recordFilename.MatchString(name) {
				continue
			}
			count++
			if bodies {
				rows = append(rows, settingsRecord(root, dir, name))
			}
		}
		root.Close()
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Name < rows[j].Name })
	return count, rows, readErr
}

func settingsRecord(root *os.Root, dir, file string) SettingsRecord {
	row := SettingsRecord{Reference: settingsRecordPrefix(dir) + file}
	page, err := settingsRecordPage(root, file)
	if err == nil && page.Name != "" {
		row.Name, row.Date, row.Text, row.More = page.Name, page.Modified, page.Content, page.Next != nil
		row.UserRequested = page.UserRequested
		return row
	}
	row.Name, row.Date = page.Name, page.Modified
	if row.Name == "" {
		row.Name = "Unreadable record " + file[:8]
		if sidecar, openErr := root.Open(filepath.Join("index", file)); openErr == nil {
			info, headerErr := recordHeader(bufio.NewReader(sidecar))
			sidecar.Close()
			if headerErr == nil && info.Name != "" {
				row.Name, row.Date = info.Name, info.Modified
				row.UserRequested = info.UserRequested
			}
		}
	}
	switch {
	case errors.Is(err, fs.ErrPermission):
		row.Issue = "Access to the record was denied."
	case errors.Is(err, fs.ErrNotExist):
		row.Issue = "The record is missing."
	default:
		row.Issue = "The stored record is unreadable."
	}
	return row
}

func settingsRecordPage(root *os.Root, name string) (RecordPage, error) {
	file, err := root.Open(name)
	if err != nil {
		return RecordPage{}, err
	}
	defer file.Close()
	return readRecord(file, 0)
}

func (m *Manager) RemoveSettingsRecord(agentID, reference string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, dir := range m.settingsRecordDirs(agentID) {
		file, found := strings.CutPrefix(reference, settingsRecordPrefix(dir))
		if !found || !recordFilename.MatchString(file) {
			continue
		}
		root, err := m.openSettingsRecordDir(dir)
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		defer root.Close()
		err = root.Remove(file)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return false, err
		}
		// The prompt index checks the authoritative file before using a row.
		// A missing or stale sidecar cannot keep the removed record visible.
		indexErr := root.Remove(filepath.Join("index", file))
		if errors.Is(indexErr, fs.ErrNotExist) {
			indexErr = nil
		}
		return err == nil, indexErr
	}
	return false, ErrNoteNotFound
}
