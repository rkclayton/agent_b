package memory

import (
	"bufio"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"harness/internal/failure"
	"harness/internal/recallquery"
)

// Each record is independently readable and removable. Its first line contains
// the directory entry; everything following the newline is the original body.
type RecordInfo struct {
	Name          string    `json:"name"`
	Modified      time.Time `json:"modified"`
	Untrusted     bool      `json:"untrusted,omitempty"`
	UserRequested bool      `json:"user_requested,omitempty"`
}

func recordFile(dir, name string) (string, error) {
	if dir == "" {
		return "", failure.Refuse("record_owner", fmt.Errorf("%w: record owner unavailable", ErrInvalidWrite))
	}
	name = strings.TrimSpace(name)
	if name == "" || !utf8.ValidString(name) || len(name) > 480 || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return "", failure.Refuse("record_name", fmt.Errorf("%w: record name must be one line of 1 to 480 bytes", ErrInvalidWrite))
	}
	sum := sha256.Sum256([]byte(strings.ToLower(name)))
	return filepath.Join(dir, fmt.Sprintf("%x.txt", sum)), nil
}

func recordHeader(reader *bufio.Reader) (RecordInfo, error) {
	var info RecordInfo
	line, err := reader.ReadSlice('\n')
	if err != nil {
		return info, err
	}
	err = json.Unmarshal(line, &info)
	return info, err
}

// Copy through a temporary file so a failed append or replacement leaves the
// previously saved record intact. Callers serialize writes with Manager.mu.
func writeRecord(dir, name, body, operation string, untrusted bool, requested *bool) (string, error) {
	path, err := recordFile(dir, name)
	if err != nil {
		return "", err
	}
	if operation != "" && operation != "append" && operation != "replace" {
		return "", failure.Refuse("record_operation", fmt.Errorf("%w: record operation must be append or replace", ErrInvalidWrite))
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	info := RecordInfo{Name: strings.TrimSpace(name), Modified: time.Now().UTC(), Untrusted: untrusted}
	var prior *bufio.Reader
	old, err := os.Open(path)
	result := "stored"
	if err == nil {
		defer old.Close()
		prior = bufio.NewReader(old)
		previous, err := recordHeader(prior)
		if err != nil {
			return "", err
		}
		if operation == "" {
			return "", failure.Refuse("record_exists", fmt.Errorf("%w: record already exists; choose append or replace", ErrInvalidWrite))
		}
		if operation == "append" {
			info.Untrusted = info.Untrusted || previous.Untrusted
			result = "appended"
		} else {
			result = "replaced"
		}
		info.UserRequested = previous.UserRequested
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if requested != nil {
		info.UserRequested = *requested
	}
	tmp, err := os.CreateTemp(dir, ".record-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	if err = json.NewEncoder(tmp).Encode(info); err != nil {
		return "", err
	}
	if prior != nil && operation == "append" {
		if _, err = io.Copy(tmp, prior); err != nil {
			return "", err
		}
	}
	if _, err = io.WriteString(tmp, body); err != nil {
		return "", err
	}
	if err = tmp.Sync(); err != nil {
		return "", err
	}
	if err = tmp.Close(); err != nil {
		return "", err
	}
	if old != nil {
		if err = old.Close(); err != nil {
			return "", err
		}
	}
	// Mirror one header per entry. A missing directory is rebuilt from the
	// authoritative records on first read, including after an interrupted save.
	if _, err := os.Stat(filepath.Join(dir, "index")); err == nil {
		if err = writeRecordIndexRow(dir, filepath.Base(path), info); err != nil {
			return "", fmt.Errorf("updating record directory entry: %w", err)
		}
	}
	if err = os.Rename(tmp.Name(), path); err != nil {
		return "", err
	}
	return result, nil
}
func (m *Manager) recordsDir(agentID string) string {
	dir := m.ownerDir(agentID)
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "records")
}

func (m *Manager) SaveRecord(agentID, name, body, operation string, untrusted bool) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return writeRecord(m.recordsDir(agentID), name, body, operation, untrusted, nil)
}

func (m *Manager) SaveKeepRecord(agentID, layer, name, body, operation string, untrusted, automatic bool, requested *bool) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	dir := m.recordsDir(agentID)
	if layer != "" {
		dir = layer + ".records"
	}
	if automatic && operation == "" {
		if untrusted {
			name = "External material"
		}
		if prior, err := openRecord(dir, name, 0); err == nil {
			if prior.Next == nil && prior.Content == body && prior.Untrusted == untrusted {
				return fmt.Sprintf("already stored %q", name), nil
			}
			name += " " + factDigest(body)
		}
	}
	result, err := writeRecord(dir, name, body, operation, untrusted, requested)
	return fmt.Sprintf("%s record %q", result, name), err
}

type RecordPage struct {
	RecordInfo
	Content string `json:"content"`
	Offset  int64  `json:"offset"`
	Next    *int64 `json:"next_offset,omitempty"`
}

func (m *Manager) recordDirs(agentID, workspace string) ([]string, error) {
	var dirs []string
	if dir := m.recordsDir(agentID); dir != "" {
		dirs = append(dirs, dir)
	}
	layers, err := m.visibleFactLayers(agentID, workspace)
	if err != nil {
		return nil, err
	}
	for _, layer := range layers {
		dirs = append(dirs, layer.path+".records")
	}
	return append(dirs, m.MachinePath()+".records"), nil
}

func (m *Manager) OpenRecord(agentID, workspace, name string, offset int64) (RecordPage, error) {
	dirs, err := m.recordDirs(agentID, workspace)
	if err != nil {
		return RecordPage{}, err
	}
	for _, dir := range dirs {
		page, err := openRecord(dir, name, offset)
		if !errors.Is(err, os.ErrNotExist) {
			return page, err
		}
	}
	return RecordPage{}, os.ErrNotExist
}
func openRecord(dir, name string, offset int64) (RecordPage, error) {
	var page RecordPage
	if offset < 0 {
		return page, fmt.Errorf("%w: offset must be nonnegative", ErrInvalidWrite)
	}
	path, err := recordFile(dir, name)
	if err != nil {
		return page, err
	}
	file, err := os.Open(path)
	if err != nil {
		return page, err
	}
	defer file.Close()
	return readRecord(file, offset)
}

func readRecord(file *os.File, offset int64) (RecordPage, error) {
	var page RecordPage
	reader := bufio.NewReader(file)
	info, err := recordHeader(reader)
	if err != nil {
		return page, err
	}
	start, err := file.Seek(0, io.SeekCurrent)
	if err != nil {
		return page, err
	}
	start -= int64(reader.Buffered())
	stat, err := file.Stat()
	if err != nil {
		return page, err
	}
	if offset > stat.Size()-start {
		return page, fmt.Errorf("%w: record offset exceeds its length", ErrInvalidWrite)
	}
	if _, err = file.Seek(start+offset, io.SeekStart); err != nil {
		return page, err
	}
	const pageBytes = 32 * 1024
	data, err := io.ReadAll(io.LimitReader(file, pageBytes+1))
	if err != nil {
		return page, err
	}
	if len(data) > 0 && !utf8.RuneStart(data[0]) {
		return page, fmt.Errorf("%w: offset splits a character", ErrInvalidWrite)
	}
	page = RecordPage{RecordInfo: info, Offset: offset}
	if len(data) > pageBytes {
		end := pageBytes
		for !utf8.RuneStart(data[end]) {
			end--
		}
		next := offset + int64(end)
		page.Next = &next
		data = data[:end]
	}
	page.Content = string(data)
	return page, nil
}
func (m *Manager) MemoryUsage(agentID string) (int, int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	data, err := os.ReadFile(m.TargetPath(agentID))
	if errors.Is(err, os.ErrNotExist) {
		return 0, 0, nil
	}
	if err != nil {
		return 0, 0, err
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) == 1 && lines[0] == "" {
		return 0, 0, nil
	}
	return len(lines), noteTokens(lines), nil
}

// Walk the directory in bounded batches. Removed files disappear from the next
// view and a missing generated index can be reconstructed from headers alone.
func (m *Manager) RecordIndex(agentID, workspace string) (string, error) {
	dirs, err := m.recordDirs(agentID, workspace)
	if err != nil {
		return "", err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var parts []string
	for _, dir := range dirs {
		index, err := recordIndex(dir)
		if err != nil {
			return "", err
		}
		if index != "" {
			parts = append(parts, index)
		}
	}
	if len(parts) == 0 {
		return "", nil
	}
	return "Stored records (open by name with recall):\n" + strings.Join(parts, "\n"), nil
}
func writeRecordIndexRow(dir, file string, info RecordInfo) error {
	data, err := json.Marshal(info)
	if err != nil {
		return err
	}
	return replaceMemoryFile(filepath.Join(dir, "index", file), string(data)+"\n")
}

func rebuildRecordIndex(dir string) error {
	entries, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer entries.Close()
	tmp, err := os.MkdirTemp(dir, ".index-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	for {
		batch, readErr := entries.ReadDir(64)
		if readErr != nil && readErr != io.EOF {
			return readErr
		}
		for _, e := range batch {
			if !e.Type().IsRegular() || len(e.Name()) != 68 || !strings.HasSuffix(e.Name(), ".txt") {
				continue
			}
			file, err := os.Open(filepath.Join(dir, e.Name()))
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return err
			}
			info, err := recordHeader(bufio.NewReader(file))
			file.Close()
			if err != nil {
				return err
			}
			data, err := json.Marshal(info)
			if err != nil {
				return err
			}
			if err = os.WriteFile(filepath.Join(tmp, e.Name()), append(data, '\n'), 0600); err != nil {
				return err
			}
		}
		if readErr == io.EOF {
			break
		}
	}
	return os.Rename(tmp, filepath.Join(dir, "index"))
}

func recordIndex(dir string) (string, error) {
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	index := filepath.Join(dir, "index")
	if _, err := os.Stat(index); errors.Is(err, os.ErrNotExist) {
		if err = rebuildRecordIndex(dir); err != nil {
			return "", err
		}
	} else if err != nil {
		return "", err
	}
	file, err := os.Open(index)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer file.Close()
	var lines []string
	for {
		entries, err := file.ReadDir(64)
		if err != nil && err != io.EOF {
			return "", err
		}
		for _, entry := range entries {
			if len(entry.Name()) != 68 || !strings.HasSuffix(entry.Name(), ".txt") || !entry.Type().IsRegular() {
				continue
			}
			if _, err := os.Stat(filepath.Join(dir, entry.Name())); errors.Is(err, os.ErrNotExist) {
				continue
			} else if err != nil {
				return "", err
			}
			record, openErr := os.Open(filepath.Join(index, entry.Name()))
			if errors.Is(openErr, os.ErrNotExist) {
				continue
			}
			if openErr != nil {
				return "", openErr
			}
			info, readErr := recordHeader(bufio.NewReader(record))
			record.Close()
			if readErr != nil {
				return "", readErr
			}
			// Quote names so an edited file cannot insert a second index line.
			mark := ""
			if info.Untrusted {
				mark = " [untrusted]"
			}
			lines = append(lines, fmt.Sprintf("%q — %s%s", info.Name, info.Modified.UTC().Format(time.RFC3339Nano), mark))
		}
		if err == io.EOF {
			break
		}
	}
	if len(lines) == 0 {
		return "", nil
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n"), nil
}

// SearchRecords streams each body with overlap so a match may cross a read
// boundary. The returned slice contains only the requested page.
func (m *Manager) SearchRecords(agentID, workspace, query string, offset, limit int) ([]RecordInfo, int, error) {
	if strings.TrimSpace(query) == "" {
		return nil, 0, nil
	}
	type hit struct {
		info  RecordInfo
		score int
	}
	var best []hit
	total := 0
	err := m.VisitRecords(agentID, workspace, recallquery.New(query), func(info RecordInfo, match recallquery.Match) {
		total++
		i := sort.Search(len(best), func(i int) bool {
			return best[i].score < match.Score || best[i].score == match.Score && best[i].info.Modified.Before(info.Modified)
		})
		if i >= offset+limit {
			return
		}
		best = append(best, hit{})
		copy(best[i+1:], best[i:])
		best[i] = hit{info, match.Score}
		best = best[:min(len(best), offset+limit)]
	})
	var page []RecordInfo
	for _, h := range best[min(max(0, offset), len(best)):] {
		page = append(page, h.info)
	}
	return page, total, err
}

// VisitRecords scans each eligible layer independently so a bad file never
// conceals a readable result in the same layer or the next.
func (m *Manager) VisitRecords(agentID, workspace string, q *recallquery.Query, visit func(RecordInfo, recallquery.Match)) error {
	dirs, err := m.recordDirs(agentID, workspace)
	if err != nil {
		return err
	}
	var first error
	for _, dir := range dirs {
		if err := visitRecordDir(dir, q, visit); err != nil && first == nil {
			first = err
		}
	}
	return first
}

func visitRecordDir(dir string, q *recallquery.Query, visit func(RecordInfo, recallquery.Match)) error {
	f, err := os.Open(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	var first error
	for {
		entries, scanErr := f.ReadDir(64)
		for _, e := range entries {
			if !e.Type().IsRegular() || len(e.Name()) != 68 || !strings.HasSuffix(e.Name(), ".txt") {
				continue
			}
			file, err := os.Open(filepath.Join(dir, e.Name()))
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err == nil {
				reader := bufio.NewReaderSize(file, 32<<10)
				var info RecordInfo
				info, err = recordHeader(reader)
				if err == nil {
					match := q.Match(info.Name)
					err = q.Scan(reader, &match)
					if err == nil && match.Score > 0 {
						visit(info, match)
					}
				}
				file.Close()
			}
			if err != nil && first == nil {
				first = err
			}
		}
		if scanErr == io.EOF {
			return first
		}
		if scanErr != nil {
			return scanErr
		}
	}
}

var recordDates = regexp.MustCompile(`^(?:\s*(?:[-*]\s+)?\d{4}-\d{2}-\d{2}(?:[T ][0-9:.+-]+Z?)?\s*[:—-]?\s*)+`)

func storedNoteName(subject, body string) string {
	name := strings.TrimSpace(subject)
	if name == "" {
		name = firstNoteWords(recordDates.ReplaceAllString(body, ""), 6)
	}
	name = strings.Join(strings.Fields(name), " ")
	runes := []rune(name)
	if len(runes) > 100 {
		name = string(runes[:100])
	}
	if name == "" {
		return "Saved note"
	}
	return name
}

// Keep a byte-identical copy before replacing the source layer. A failed source
// update can retry against the same copy without duplicating or overwriting it.
func archiveMemoryLine(dir, line string) (string, error) {
	// Preserve provenance, dated revisions and the original reference alongside
	// the readable body before changing the source layer.
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	if err := replaceMemoryFile(filepath.Join(dir, factDigest(line)+".legacy"), line); err != nil {
		return "", err
	}

	plain, fact := splitFact(line)
	note := parseNote(plain)
	// Hand-edited legacy notes can have significant trailing whitespace.
	// Provenance belongs to the enclosing line rather than its record body.
	if !provenancePattern.MatchString(strings.TrimSpace(plain)) {
		note.Text += plain[len(strings.TrimRightFunc(plain, unicode.IsSpace)):]
	}

	name := storedNoteName(fact.Subject, note.Text)
	for attempt := 0; attempt < 2; attempt++ {
		path, err := recordFile(dir, name)
		if err != nil {
			return "", err
		}
		f, err := os.Open(path)
		if errors.Is(err, os.ErrNotExist) {
			requested := fact.UserRequested || fact.Author == ""
			_, err = writeRecord(dir, name, note.Text, "", note.UntrustedInTurn, &requested)
			return name, err
		}
		if err != nil {
			return "", err
		}
		reader := bufio.NewReader(f)
		info, err := recordHeader(reader)
		if err != nil {
			f.Close()
			return "", err
		}
		data, err := io.ReadAll(io.LimitReader(reader, int64(len(note.Text))+1))
		f.Close()
		if err != nil {
			return "", err
		}
		if string(data) == note.Text && info.Untrusted == note.UntrustedInTurn && info.UserRequested == (fact.UserRequested || fact.Author == "") {
			return name, nil
		}
		name = storedNoteName(fact.Subject, note.Text) + " " + factDigest(line)
	}
	return "", fmt.Errorf("could not preserve both named records")
}

func spillMemoryLines(dir string, lines []string, budget int) ([]string, []string, error) {
	var moved []string
	for len(lines) > 0 && exceedsNoteBudget(lines, budget) {
		longest := 0
		for i := range lines {
			if utf8.RuneCountInString(noteTextOf(lines[i])) > utf8.RuneCountInString(noteTextOf(lines[longest])) {
				longest = i
			}
		}
		name, err := archiveMemoryLine(dir, lines[longest])
		if err != nil {
			return nil, nil, err
		}
		moved = append(moved, name)
		lines = append(lines[:longest], lines[longest+1:]...)
	}
	return lines, moved, nil
}

// MigrateRecords operates on active layers only. Historical removals and
// replacements are left in their original ownership domain.
func (m *Manager) MigrateRecords() (moved, kept int, changed bool, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	dir := m.Dir()
	if err = os.MkdirAll(dir, 0700); err != nil {
		return
	}
	marker := filepath.Join(dir, ".named-records-v1")
	if _, e := os.Stat(marker); e == nil {
		return
	} else if !errors.Is(e, os.ErrNotExist) {
		err = e
		return
	}
	entries, e := os.ReadDir(dir)
	if e != nil {
		err = e
		return
	}
	paths := []string{m.SharedPath()}
	for _, entry := range entries {
		n := entry.Name()
		p := filepath.Join(dir, n)
		if p != paths[0] && !strings.HasPrefix(n, "agent-") && entry.Type().IsRegular() && strings.HasSuffix(n, ".md") && !strings.HasSuffix(n, "-removed.md") && !strings.HasSuffix(n, "-replaced.md") {
			paths = append(paths, p)
		}
	}
	for _, p := range paths {
		data, e := os.ReadFile(p)
		if errors.Is(e, os.ErrNotExist) {
			continue
		}
		if e != nil {
			err = e
			return
		}
		var remaining []string
		dirty := false
		for _, line := range strings.SplitAfter(string(data), "\n") {
			if strings.TrimSpace(line) == "" {
				remaining = append(remaining, line)
				continue
			}
			raw := strings.TrimRight(line, "\r\n")
			if utf8.RuneCountInString(noteTextOf(raw)) <= 200 {
				kept++
				remaining = append(remaining, line)
				continue
			}
			if _, e = archiveMemoryLine(p+".records", raw); e != nil {
				err = e
				return
			}
			moved++
			dirty = true
		}
		if dirty {
			if e = replaceMemoryFile(p, strings.Join(remaining, "")); e != nil {
				err = e
				return
			}
		}
	}
	err = replaceMemoryFile(marker, fmt.Sprintf("%d %d\n", moved, kept))
	changed = err == nil
	return
}
