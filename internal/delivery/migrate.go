package delivery

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"harness/internal/events"
	"harness/internal/session"
)

type Migration struct{ Chats, Older, Untouched int }
type legacy struct {
	ID   string
	At   time.Time
	Item Item
}
type moveRecord struct{ From, To string }

// Stream receipts only. Memory is proportional to the flat files still
// present, independent of the number of lines or size of chat history.
func scanReceipts(path, original string, remaining map[string]legacy) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	reader := bufio.NewReaderSize(f, 64<<10)
	for {
		line, err := reader.ReadSlice('\n')
		if err == bufio.ErrBufferFull {
			take := bytes.Contains(line, []byte(events.FilesDelivered))
			var all []byte
			if take {
				all = append(all, line...)
			}
			for err == bufio.ErrBufferFull {
				line, err = reader.ReadSlice('\n')
				if take {
					if len(all)+len(line) > 16<<20 {
						return fmt.Errorf("oversize delivery receipt")
					}
					all = append(all, line...)
				}
			}
			line = all
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if !bytes.Contains(line, []byte(events.FilesDelivered)) {
			continue
		}
		var row struct {
			Type string
			TS   time.Time
			ID   string `json:"session_id"`
			Data Result
		}
		if err := json.Unmarshal(line, &row); err != nil || row.Type != events.FilesDelivered || row.ID == "" || !strings.EqualFold(filepath.Clean(row.Data.ExchangeFolder), filepath.Clean(original)) {
			continue
		}
		for _, item := range row.Data.Items {
			name := item.ExchangePath
			if item.DeliveredPath != "" && !strings.EqualFold(filepath.Clean(item.DeliveredPath), filepath.Join(original, name)) {
				continue
			}
			if !bare(name) || (item.Status != "copied" && item.Status != "identical") {
				continue
			}
			old, ok := remaining[name]
			if ok && (old.ID == "" || row.TS.After(old.At)) {
				remaining[name] = legacy{row.ID, row.TS, item}
			}
		}
	}
}

func (m *Manager) Migrate(original, profile string, paths []string, rows []session.ListEntry) (Migration, error) {
	var result Migration
	folder, err := m.cfg().ResolvedExchangeFolder()
	if err != nil {
		return result, err
	}
	if filepath.IsAbs(profile) {
		if _, err := os.Stat(filepath.Join(profile, "finished-"+key(folder)+".done")); err == nil {
			return result, nil
		}
	}
	done := filepath.Join(stateDir, "sorted-"+key(profile))
	if root, e := tree(folder, false); e == nil {
		_, e = root.Lstat(done)
		root.Close()
		if e == nil {
			return result, nil
		}
	}
	entries, err := os.ReadDir(folder)
	if os.IsNotExist(err) {
		return result, nil
	}
	if err != nil {
		return result, err
	}
	pending := map[string]legacy{}
	for _, entry := range entries {
		if entry.Type().IsRegular() {
			pending[entry.Name()] = legacy{}
		}
	}
	if len(pending) == 0 {
		return result, nil
	}
	for _, path := range paths {
		if err = scanReceipts(path, original, pending); err != nil {
			return result, err
		}
	}
	var ordered []legacy
	for _, v := range pending {
		if v.ID == "" {
			result.Untouched++
			continue
		}
		ordered = append(ordered, v)
	}

	if len(ordered) == 0 {
		if filepath.IsAbs(profile) {
			if err := os.WriteFile(filepath.Join(profile, "finished-"+key(folder)+".done"), []byte("sorted"), 0600); err != nil {
				return result, err
			}
		}
		return result, nil
	}
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].At.Equal(ordered[j].At) {
			return ordered[i].Item.ExchangePath < ordered[j].Item.ExchangePath
		}
		return ordered[i].At.After(ordered[j].At)
	})
	current := map[string]session.ListEntry{}
	for _, row := range rows {
		current[row.ID] = row
	}
	groups := map[string]string{}
	for _, entry := range ordered {
		if row, ok := current[entry.ID]; ok && groups[row.ID] == "" {
			groups[row.ID] = m.group(row)
		}
	}
	treeMu.Lock()
	defer treeMu.Unlock()
	exchange, err := os.OpenRoot(folder)
	if err != nil {
		return result, err
	}
	defer exchange.Close()
	r, err := tree(folder, true)
	if err != nil {
		return result, err
	}
	defer r.Close()
	for _, entry := range ordered {
		row, alive := current[entry.ID]
		dir := "Older"
		if alive {
			entry.ID = ChatKey(row.ID, row.Created)
			h, e := place(r, entry.ID, groups[row.ID], row.Label)
			if e != nil {
				return result, e
			}
			dir = h.Dir
		} else if err = checkedDir(r, dir, true); err != nil {
			return result, err
		}
		if err = sortOne(exchange, r, entry, dir, alive); err != nil {
			return result, err
		}
		if alive {
			result.Chats++
		} else {
			result.Older++
		}
	}
	return result, writeRecord(r, done, result)
}

func sortOne(exchange, r *os.Root, entry legacy, dir string, alive bool) error {
	item := entry.Item
	from := item.ExchangePath
	st, err := exchange.Lstat(from)
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() {
		return fmt.Errorf("legacy item changed type")
	}
	record := filepath.Join(stateDir, "move-"+key(from))
	var move moveRecord
	if err = readRecord(r, record, &move); os.IsNotExist(err) {
		base := from
		if alive {
			p := filepath.Base(filepath.FromSlash(strings.ReplaceAll(item.SourcePath, `\`, "/")))
			if bare(p) {
				base = p
			}
			var previous receipt
			if err = readRecord(r, sourceKey(entry.ID, item.SourcePath), &previous); err == nil {
				dir = filepath.Join(dir, "older")
				if err = checkedDir(r, dir, true); err != nil {
					return err
				}
				base = from
			} else if !os.IsNotExist(err) {
				return err
			}
		}
		for n := 1; ; n++ {
			to := filepath.Join(dir, collisionName(base, n))
			if _, e := r.Lstat(to); os.IsNotExist(e) {
				move = moveRecord{from, to}
				break
			} else if e != nil {
				return e
			}
		}
		// Write ahead so a stop between linking and unlinking is recoverable.
		if err = writeRecord(r, record, move); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	parent := filepath.Dir(move.To)
	if move.From != from || !(parent == dir || parent == filepath.Join(dir, "older")) || !bare(filepath.Base(move.To)) {
		return fmt.Errorf("invalid migration target")
	}
	if err = checkedDir(r, parent, false); err != nil {
		return err
	}
	to := filepath.Join("Files", move.To)
	if err = exchange.Link(from, to); err != nil {
		other, e := exchange.Lstat(to)
		if e != nil || !os.SameFile(st, other) {
			return err
		}
	}
	if alive {
		relative := filepath.Base(move.To)
		if filepath.Base(parent) == "older" {
			relative = filepath.Join("older", relative)
		} else {
			if err = incrementCount(r, entry.ID); err != nil {
				return err
			}
			if err = writeRecord(r, sourceKey(entry.ID, item.SourcePath), receipt{relative, item.SHA256}); err != nil {
				return err
			}
		}
		if err = writeRecord(r, aliasKey(entry.ID, from), receipt{relative, item.SHA256}); err != nil {
			return err
		}
	}
	a, err := exchange.Lstat(from)
	if err != nil {
		return err
	}
	b, err := exchange.Lstat(to)
	if err != nil {
		return err
	}
	if !os.SameFile(st, a) || !os.SameFile(a, b) {
		return fmt.Errorf("legacy item changed during move")
	}
	return exchange.Remove(from)
}
