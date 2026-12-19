package projection

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// CacheEntryPath is where one journal's snapshot lives. The name is the journal's
// own base name, so the mapping is obvious to anyone reading the folder, and the
// directory is the caller's to choose — it is never inside `chats/`.
func CacheEntryPath(dir, journal string) string {
	base := strings.TrimSuffix(filepath.Base(journal), filepath.Ext(journal))
	return filepath.Join(dir, base+".json")
}

func restoreFingerprint(journal string) string {
	info, err := os.Stat(journal)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%d %d\n", info.Size(), info.ModTime().UnixNano())
}

func UnchangedRestoreFailure(dir, journal string) bool {
	signature := restoreFingerprint(journal)
	if signature == "" {
		return false
	}
	recorded, err := os.ReadFile(CacheEntryPath(dir, journal) + ".failed")
	return err == nil && signature == string(recorded)
}

// ClearRestoreFailure forgets a recorded failure so a repaired journal is read again.
func ClearRestoreFailure(dir, journal string) error {
	if err := os.Remove(CacheEntryPath(dir, journal) + ".failed"); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func RecordRestoreFailure(dir, journal string) error {
	signature := restoreFingerprint(journal)
	if signature == "" {
		return nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	cache := CacheEntryPath(dir, journal)
	// A repaired journal can have the same length as the failed version.
	// Invalidate its old projection so a modified journal is read from disk.
	if err := os.Remove(cache); err != nil && !os.IsNotExist(err) {
		return err
	}
	return os.WriteFile(cache+".failed", []byte(signature), 0o600)
}

// ProjectTailPatches folds only complete records after from onto state and returns
// the wire patches for those records. A reconnect uses it with the last snapshot it
// actually delivered, so it does not resend the retained store.
func ProjectTailPatches(journal string, from int64, state Snapshot) (Snapshot, []Patch, error) {
	file, err := os.Open(journal)
	if err != nil {
		return Snapshot{}, nil, err
	}
	defer file.Close()
	if _, err := file.Seek(from, io.SeekStart); err != nil {
		return Snapshot{}, nil, err
	}
	records, _, err := read(filepath.Base(journal), file, 0)
	if err != nil {
		return Snapshot{}, nil, err
	}
	patches := make([]Patch, 0, len(records))
	for _, record := range records {
		record.Cursor.Offset += from
		next, patch, nextErr := Next(state, record)
		if nextErr != nil {
			return Snapshot{}, nil, fmt.Errorf("project %s at byte %d: %w", journal, record.Cursor.Offset, nextErr)
		}
		state = next
		if len(patch.Operations) > 0 {
			patches = append(patches, patch)
		}
	}
	return state, patches, nil
}

// PruneCachedSnapshots removes retired full projections and metadata for deleted chats.
func PruneCachedSnapshots(dir string, journals []string) {
	if strings.TrimSpace(dir) == "" {
		return
	}
	keep := map[string]bool{}
	for _, journal := range journals {
		keep[strings.ToLower(filepath.Base(CacheEntryPath(dir, journal)))] = true
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := strings.ToLower(strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(entry.Name(), ".part"), ".slim"), ".failed"), ".list"))
		if strings.HasSuffix(name, ".json") && (!keep[name] || strings.EqualFold(entry.Name(), name) || strings.HasSuffix(strings.ToLower(entry.Name()), ".json.part")) {
			_ = os.Remove(filepath.Join(dir, entry.Name()))
		}
	}
}
