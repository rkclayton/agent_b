package memory

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// TombstoneRetention is (c)'s STATED PERIOD. A note the operator deletes is kept this
// long and can be restored. Thirty days matches the operator-files log retention already in the
// configuration, so there is one answer to how long this installation keeps things.
const TombstoneRetention = 30 * 24 * time.Hour

// ParseNoteLine reads one stored line into its parts. It exists so a caller outside
// this package can check what the LOADER will see, rather than re-implementing the
// line format and drifting from it.
func ParseNoteLine(line string) Note { return parseNote(line) }

// normalizedNote is (d): the comparison that decides whether a correction is one the
// layer already holds. Case and run-length of whitespace are not meaning, so two
// corrections differing only in those are one note rather than two.
func normalizedNote(text string) string {
	return strings.ToLower(strings.Join(strings.Fields(text), " "))
}

// SameNote reports whether two note texts say the same thing under (d)'s rule. Either
// side may arrive as a whole line or as bare words.
func SameNote(left, right string) bool {
	return normalizedNote(noteTextOf("- "+strings.TrimPrefix(strings.TrimSpace(left), "- "))) ==
		normalizedNote(noteTextOf("- "+strings.TrimPrefix(strings.TrimSpace(right), "- ")))
}

// MachinePath is (e): A THIRD LAYER, for facts about this box rather than about a
// folder or about the agent, such as the interpreter paths, the shell dialect and
// whether the service split is in place. It sits beside the other two in the same
// directory and is loaded the same way, so nothing has to be migrated: a layer is a
// file.
func (m *Manager) MachinePath() string { return filepath.Join(m.Dir(), "machine.md") }

// LoadMachine loads the machine layer for a prompt, exactly as the agent layer is
// loaded and under the same budget.
func (m *Manager) LoadMachine(ctx context.Context, connectionID string) (string, string, error) {
	return m.load(ctx, m.MachinePath(), connectionID, "Facts about this machine, gathered from earlier sessions:")
}

// ReadMachine reads it back verbatim.
func (m *Manager) ReadMachine() (string, error) { return m.readPath(m.MachinePath()) }

// MachineNotes lists the layer.
func (m *Manager) MachineNotes() ([]Note, error) { return m.Notes(m.MachinePath()) }

// tombstonePath is where a removed note waits out TombstoneRetention. It sits beside
// the layer it came from, so restoring never has to guess which layer that was.
func tombstonePath(path string) string {
	extension := filepath.Ext(path)
	return strings.TrimSuffix(path, extension) + "-removed" + extension
}

// rememberRemoved appends the lines a removal dropped, each stamped with the day it
// was removed so the retention can be applied without a second store. Expired entries
// are pruned on the way through, since the file is read and written here anyway.
func (m *Manager) rememberRemoved(path string, lines []string) error {
	if len(lines) == 0 {
		return nil
	}
	tomb := tombstonePath(path)
	kept := livingTombstones(tomb)
	stamp := time.Now().UTC().Format("2006-01-02")
	for _, line := range lines {
		text := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "- "))
		if text == "" {
			continue
		}
		// The stamp REPLACES the note's own date rather than preceding it. Two dates
		// on one line would leave the second inside the note's words, and a restore
		// would then bring back the date as part of the note and drop the trailing
		// provenance with it.
		if date := parseNote(line).Date; date != "" {
			text = strings.TrimSpace(strings.TrimPrefix(text, date))
		}
		kept = append(kept, "- "+stamp+" "+text)
	}
	if err := os.MkdirAll(filepath.Dir(tomb), 0o755); err != nil {
		return err
	}
	return os.WriteFile(tomb, []byte(strings.Join(kept, "\n")+"\n"), 0o600)
}

// livingTombstones are the removed notes still inside the retention window.
func livingTombstones(tomb string) []string {
	data, err := os.ReadFile(tomb)
	if err != nil {
		return nil
	}
	cutoff := time.Now().UTC().Add(-TombstoneRetention)
	kept := []string{}
	for _, line := range strings.Split(normalize(string(data)), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		removedAt, err := time.Parse("2006-01-02", parseNote(line).Date)
		// A line with no readable date is KEPT: losing it is the one outcome the
		// tombstone exists to prevent.
		if err == nil && removedAt.Before(cutoff) {
			continue
		}
		kept = append(kept, line)
	}
	return kept
}

// Layer is one memory file: which kind it is, the bare file name that names it, and
// its path. The folder layer's file name is derived from a hash of the folder, so the
// folder itself cannot be recovered from it — which is why an action names the FILE
// rather than the folder, and why LayerPath validates that name instead of trusting a
// path from a caller.
type Layer struct {
	Kind string `json:"kind"`
	File string `json:"file"`
	Path string `json:"path"`
}

// Layers lists the memory files in the directory: the machine layer, every agent
// layer, and every folder layer. Tombstones are not layers.
func (m *Manager) Layers() ([]Layer, error) {
	entries, err := os.ReadDir(m.Dir())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	// A layer whose LAST note was removed has no file left, because the removal deletes
	// an empty layer. Its tombstone is still there and its undo must still be offered,
	// so a tombstone with no live counterpart contributes the layer it came from.
	names := map[string]bool{}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".md") {
			continue
		}
		if strings.HasSuffix(name, "-removed.md") {
			names[strings.TrimSuffix(name, "-removed.md")+".md"] = true
			continue
		}
		names[name] = true
	}
	out := []Layer{}
	for name := range names {
		kind := "folder"
		switch {
		case name == "machine.md":
			kind = "machine"
		case strings.HasPrefix(name, "agent-"):
			kind = "agent"
		}
		out = append(out, Layer{Kind: kind, File: name, Path: filepath.Join(m.Dir(), name)})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].File < out[j].File
	})
	return out, nil
}

// LayerPath resolves a bare layer file name to its path. A name carrying a separator,
// a drive, a parent reference or any extension but .md is refused: the only paths this
// package will act on from outside are the files in its own directory.
func (m *Manager) LayerPath(file string) (string, error) {
	name := strings.TrimSpace(file)
	// Both separators are refused on every platform, not just the one this is built
	// for: on Linux filepath.Base leaves a backslash alone, so a Windows-shaped
	// nested name would pass a check that only asked filepath. CI caught exactly that.
	if name == "" || strings.ContainsAny(name, "/\\") || name != filepath.Base(name) ||
		!strings.HasSuffix(name, ".md") || strings.HasSuffix(name, "-removed.md") {
		return "", fmt.Errorf("not a memory layer file: %q", file)
	}
	path := filepath.Join(m.Dir(), name)
	// Belt and braces: the joined path must still be directly inside the directory.
	if filepath.Dir(path) != filepath.Clean(m.Dir()) {
		return "", fmt.Errorf("not a memory layer file: %q", file)
	}
	return path, nil
}
