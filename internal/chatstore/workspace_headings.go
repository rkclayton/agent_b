package chatstore

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

// WorkspaceHeadings stores desktop list membership separately from registered
// access and legacy category assignments. A missing file is the migration flag.
func (s *Store) WorkspaceHeadings(seeds map[string]string, key, path string) (map[string]string, error) {
	metadataIO.Lock()
	defer metadataIO.Unlock()
	name := filepath.Join(s.root, ".agentb-workspaces.json")
	headings := map[string]string{}
	blob, err := os.ReadFile(name)
	first := errors.Is(err, os.ErrNotExist)
	if first {
		for id, workspace := range seeds {
			headings[id] = workspace
		}
	} else if err != nil {
		return nil, err
	} else if err := json.Unmarshal(blob, &headings); err != nil {
		return nil, err
	}
	if headings == nil {
		headings = map[string]string{}
	}
	changed := key != "" && headings[key] != path
	if changed && path == "" {
		delete(headings, key)
	} else if changed {
		headings[key] = path
	}
	if !first && !changed {
		return headings, nil
	}
	if first {
		if err := os.MkdirAll(s.root, 0o700); err != nil {
			return nil, err
		}
	}
	blob, err = json.Marshal(headings)
	if err != nil {
		return nil, err
	}
	temp := name + ".tmp"
	if err := os.WriteFile(temp, blob, 0o600); err != nil {
		return nil, err
	}
	if err := os.Rename(temp, name); err != nil {
		_ = os.Remove(temp)
		return nil, err
	}
	return headings, nil
}
