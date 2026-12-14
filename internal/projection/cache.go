package projection

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

type CacheKey struct {
	SchemaVersion int
	LogIdentity   string
	Offset        int64
}

// Cache is an optional rebuildable optimization. It never writes projection state.
type Cache struct {
	mu      sync.Mutex
	entries map[CacheKey]cachedSnapshot
}

type cachedSnapshot struct {
	encoded        []byte
	toolWorkspaces map[int]string
	lastSaid       string
	lastSaidKey    string
}

func NewCache() *Cache { return &Cache{entries: map[CacheKey]cachedSnapshot{}} }

func (c *Cache) ProjectFile(path string, through int64) (Snapshot, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return Snapshot{}, err
	}
	offset := through
	if offset == 0 {
		info, statErr := os.Stat(abs)
		if statErr != nil {
			return Snapshot{}, statErr
		}
		offset = info.Size()
	}
	key := CacheKey{SchemaVersion: SchemaVersion, LogIdentity: filepath.Clean(abs), Offset: offset}
	c.mu.Lock()
	if cached, ok := c.entries[key]; ok {
		c.mu.Unlock()
		var value Snapshot
		if err := json.Unmarshal(cached.encoded, &value); err != nil {
			return Snapshot{}, fmt.Errorf("decode cached projection %s: %w", abs, err)
		}
		applyToolWorkspaces(value.Chat, cached.toolWorkspaces)
		value.LastSaid, value.lastSaidKey = cached.lastSaid, cached.lastSaidKey
		return value, nil
	}
	c.mu.Unlock()
	// the cache keeps the state and drops the patches, so it asks
	// for the state only and does not pay the per-record diff.
	value, err := ProjectFileState(abs, offset)
	if err != nil {
		return Snapshot{}, fmt.Errorf("project cache %s: %w", abs, err)
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return Snapshot{}, fmt.Errorf("encode cached projection %s: %w", abs, err)
	}
	cached := cachedSnapshot{encoded: encoded, toolWorkspaces: collectToolWorkspaces(value.Chat), lastSaid: value.LastSaid, lastSaidKey: value.lastSaidKey}
	c.mu.Lock()
	c.entries[key] = cached
	c.mu.Unlock()
	return value, nil
}

// Cache the private file bindings without sending them with chat snapshots.
func collectToolWorkspaces(chat []ChatEntry) map[int]string {
	var result map[int]string
	for i, entry := range chat {
		if entry.ToolWorkspace != "" {
			if result == nil {
				result = make(map[int]string)
			}
			result[i] = entry.ToolWorkspace
		}
	}
	return result
}

func (snapshot Snapshot) RetainedToolWorkspaces() map[int]string {
	return collectToolWorkspaces(snapshot.Chat)
}

func applyToolWorkspaces(chat []ChatEntry, workspaces map[int]string) {
	for i, workspace := range workspaces {
		if i >= 0 && i < len(chat) {
			chat[i].ToolWorkspace = workspace
		}
	}
}

func (c *Cache) Clear() {
	c.mu.Lock()
	c.entries = map[CacheKey]cachedSnapshot{}
	c.mu.Unlock()
}
