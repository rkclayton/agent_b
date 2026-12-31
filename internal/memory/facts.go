package memory

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"harness/internal/failure"
)

const (
	factMarker       = " <!--agentb-fact:"
	currentFactLine  = "- [current fact] "
	maxFactBytes     = 4096 // item 35h: was 1024; a note of about 1,300 bytes was refused
	maxFactLabel     = 120
	maxFactRevisions = 8
	// maxFactRecordBytes bounds one encoded record: the current text and every revision
	// at full size with JSON escaping, labels and dates, in base64 (was 32 KiB at 1024-byte facts).
	maxFactRecordBytes = 4 * ((maxFactRevisions+1)*(2*maxFactBytes+64) + 4*maxFactLabel + 256) / 3
	maxFactsPerLayer   = 256
)

type Revision struct {
	Date string `json:"date"`
	Text string `json:"text"`
}

type factRecord struct {
	// Author is the permanent owner id of the agent that wrote the note. A note
	// without one is the operator's (item 3am).
	Author        string        `json:"author,omitempty"`
	UserRequested bool          `json:"user_requested,omitempty"`
	ID            string        `json:"id"`
	Subject       string        `json:"subject,omitempty"`
	Key           string        `json:"key,omitempty"`
	History       []Revision    `json:"history,omitempty"`
	Verification  *Prerequisite `json:"verification,omitempty"`
}

type Prerequisite struct {
	Target    string `json:"target"`
	Scope     string `json:"scope"`
	Stamp     string `json:"stamp"`
	Recipe    string `json:"recipe"`
	Evidence  string `json:"evidence"`
	Chat      string `json:"chat,omitempty"`
	Verified  string `json:"verified"`
	Workspace string `json:"-"`
	Directory string `json:"directory,omitempty"`
}

func (p Prerequisite) EvidenceReference() string {
	if p.Chat == "" {
		return p.Evidence
	}
	return p.Chat + "/" + p.Evidence
}

type Fact struct {
	Note
	Reference     string        `json:"reference,omitempty"`
	Layer         string        `json:"layer"`
	Subject       string        `json:"subject,omitempty"`
	Key           string        `json:"key,omitempty"`
	History       []Revision    `json:"history,omitempty"`
	Verification  *Prerequisite `json:"verification,omitempty"`
	Author        string        `json:"-"`
	UserRequested bool          `json:"user_requested,omitempty"`
	SavedBy       string        `json:"saved_by,omitempty"`
	Line          string        `json:"-"`
}

type factLayer struct{ path, label string }

func splitFact(line string) (string, factRecord) {
	plain, encoded, found := strings.Cut(line, factMarker)
	if !found {
		return line, factRecord{}
	}
	var fact factRecord
	if len(encoded) <= maxFactRecordBytes && strings.HasSuffix(encoded, "-->") {
		data, err := base64.RawURLEncoding.DecodeString(strings.TrimSuffix(encoded, "-->"))
		if err == nil {
			_ = json.Unmarshal(data, &fact)
		}
	}
	return plain, fact
}

func visibleMemoryLine(line string) string {
	plain, _, _ := strings.Cut(line, factMarker)
	return plain
}

func encodeFact(line string, record factRecord) string {
	var data bytes.Buffer
	encoder := json.NewEncoder(&data)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(record)
	return line + factMarker + base64.RawURLEncoding.EncodeToString(bytes.TrimSpace(data.Bytes())) + "-->"
}

func factDigest(value string) string {
	digest := sha256.Sum256([]byte(value))
	return hex.EncodeToString(digest[:16])
}

func memoryReference(path, id string) string {
	return "note." + factDigest(filepath.Clean(path)) + "." + id
}

func recordID(line string, fact factRecord) string {
	if fact.ID != "" {
		return fact.ID
	}
	return "legacy-" + factDigest(strings.TrimSpace(line))
}

func (m *Manager) visibleFactLayers(agentID, workspace string) ([]factLayer, error) {
	layers := []factLayer{{m.SharedPath(), "shared"}}
	if profile := m.ProfileNotesPath(); profile != layers[0].path {
		layers = append(layers, factLayer{profile, "profile"})
	}
	if target := m.TargetPath(agentID); target != layers[0].path {
		layers = append(layers, factLayer{target, "private"})
	}
	if workspace != "" {
		path, err := m.FolderPath(workspace)
		if err != nil {
			return nil, err
		}
		layers = append(layers, factLayer{path, "folder"})
	}
	return layers, nil
}

func (m *Manager) Facts(agentID, workspace string, history bool) ([]Fact, error) {
	facts, _, err := m.readFacts(agentID, workspace, history, false)
	return facts, err
}

func (m *Manager) SettingsFacts(agentID, workspace string) ([]Fact, []string, error) {
	return m.readFacts(agentID, workspace, true, true)
}

func (m *Manager) readFacts(agentID, workspace string, history, partial bool) ([]Fact, []string, error) {
	layers, err := m.visibleFactLayers(agentID, workspace)
	if err != nil {
		return nil, nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []Fact{}
	var unreadable []string
	for _, layer := range layers {
		data, err := os.ReadFile(layer.path)
		if err != nil && !os.IsNotExist(err) {
			if !partial {
				return nil, nil, err
			}
			unreadable = append(unreadable, layer.label)
			continue
		}
		lines := strings.Split(normalize(string(data)), "\n")
		ids := make(map[string]int)
		start := len(out)
		for _, line := range lines {
			if strings.TrimSpace(line) == "" {
				continue
			}
			plain, fact := splitFact(line)
			reference := memoryReference(layer.path, recordID(plain, fact))
			ids[reference]++
			entry := Fact{Note: parseNote(plain), Layer: layer.label, Line: plain, Subject: fact.Subject, Key: fact.Key, Reference: reference, Verification: fact.Verification, Author: fact.Author, UserRequested: fact.UserRequested}
			if history {
				entry.History = fact.History
			}
			out = append(out, entry)
		}
		for index := start; index < len(out); index++ {
			if ids[out[index].Reference] > 1 {
				out[index].Reference = ""
			}
		}
	}
	return out, unreadable, nil
}

// Learned counts, from the files themselves, the notes this agent saved and the notes
// that came from the operator. Another agent's notes are in neither (item 3am).
func (m *Manager) Learned(agentID string) (saved, yours int, err error) {
	facts, err := m.Facts(agentID, "", false)
	if err != nil {
		return 0, 0, err
	}
	agent, ok := m.memoryAgent(agentID)
	if !ok {
		return 0, 0, ErrNoteNotFound
	}
	for _, fact := range facts {
		switch fact.Author {
		case agent.OwnerID:
			saved++
		case "":
			yours++
		}
	}
	records, err := os.ReadDir(m.recordsDir(agentID))
	if err != nil && !os.IsNotExist(err) {
		return 0, 0, err
	}
	for _, record := range records {
		if !record.IsDir() && !strings.HasPrefix(record.Name(), ".") {
			saved++
		}
	}
	return saved, yours, nil
}

// ShareableFacts includes move actions only for stores in the selected view.
func ShareableFacts(agentID string, facts []Fact) []ShareableNote {
	var notes []ShareableNote
	for _, fact := range facts {
		if fact.Reference == "" || !shareableNote(fact.Line) {
			continue
		}
		switch fact.Layer {
		case "private":
			notes = append(notes, ShareableNote{AgentID: agentID, Line: fact.Line, Reference: fact.Reference})
		case "profile":
			notes = append(notes, ShareableNote{Line: fact.Line, Reference: fact.Reference})
		}
	}
	return notes
}

func (m *Manager) ReferencePath(agentID, workspace, reference string) (string, error) {
	layers, err := m.visibleFactLayers(agentID, workspace)
	if err != nil {
		return "", err
	}
	prefix, id, ok := strings.Cut(reference, ".")
	if !ok || prefix != "note" {
		return "", ErrNoteNotFound
	}
	store, factID, ok := strings.Cut(id, ".")
	if !ok || factID == "" {
		return "", ErrNoteNotFound
	}
	for _, layer := range layers {
		if store == factDigest(filepath.Clean(layer.path)) {
			return layer.path, nil
		}
	}
	return "", ErrNoteNotFound
}

func sameFactKey(left, right string) bool {
	return normalizedNote(left) == normalizedNote(right)
}

func saveFactInLines(path string, lines []string, write Write) ([]string, bool, error) {
	text, subject, key := strings.TrimSpace(write.Note), strings.TrimSpace(write.Subject), strings.TrimSpace(write.Fact)
	if len(text) > maxFactBytes {
		return nil, false, failure.Refuse("fact_bytes", fmt.Errorf("%w: a fact must fit in one line of at most %d bytes; this one is %d bytes", ErrInvalidWrite, maxFactBytes, len(text)))
	}
	if strings.IndexFunc(text, unicode.IsControl) >= 0 || strings.Contains(text, factMarker) {
		return nil, false, failure.Refuse("fact_line", fmt.Errorf("%w: a fact must fit in one line of at most %d bytes; this one has a line break", ErrInvalidWrite, maxFactBytes))
	}
	if len(subject) > maxFactLabel || len(key) > maxFactLabel || strings.IndexFunc(subject+key, unicode.IsControl) >= 0 {
		return nil, false, failure.Refuse("fact_label", fmt.Errorf("%w: fact labels must fit in one line of at most %d bytes", ErrInvalidWrite, maxFactLabel))
	}
	if (subject == "") != (key == "") || (write.Reference == "" && key == "") {
		return nil, false, failure.Refuse("fact_pair", fmt.Errorf("%w: give both subject and fact, or an existing reference", ErrInvalidWrite))
	}
	found, structured := -1, 0
	adopting := false
	record := factRecord{Subject: subject, Key: key}
	for index, line := range lines {
		plain, existing := splitFact(line)
		if existing.ID != "" {
			structured++
		}
		id := recordID(plain, existing)
		match := write.Reference != "" && write.Reference == memoryReference(path, id)
		if write.Reference == "" && existing.ID != "" && parseNote(plain).Scope == write.Scope {
			match = sameFactKey(existing.Subject, subject) && sameFactKey(existing.Key, key)
		}
		if !match {
			continue
		}
		if found >= 0 {
			return nil, false, failure.Refuse("fact_ambiguous", fmt.Errorf("%w: the target is ambiguous", ErrNoteNotFound))
		}
		found, record = index, existing
		adopting = existing.ID == ""
		record.ID = id
		if record.Subject == "" && record.Key == "" {
			record.Subject, record.Key = subject, key
		}
	}
	if (found < 0 || adopting) && structured >= maxFactsPerLayer {
		return nil, false, failure.Refuse("fact_full", fmt.Errorf("%w: this memory store holds %d of %d facts; remove one (remember with its reference and an empty note) to make room", ErrMemoryFull, structured, maxFactsPerLayer))
	}
	if found < 0 {
		if write.Reference != "" {
			return nil, false, ErrNoteNotFound
		}
		record.ID = "fact-" + rand.Text()
	} else {
		old := parseNote(lines[found])
		if old.Scope != "" && old.Scope != write.Scope {
			return nil, false, ErrScopeMismatch
		}
		if old.Text == text && record.Verification == nil && write.Verification == nil {
			return lines, true, nil
		}
		prior := old.Text
		if len(prior) > maxFactBytes || strings.IndexFunc(prior, unicode.IsControl) >= 0 {
			return nil, false, failure.Refuse("fact_revision", fmt.Errorf("the prior value exceeds the %d-byte revision limit", maxFactBytes))
		}
		record.History = append(record.History, Revision{Date: time.Now().UTC().Format(time.RFC3339Nano), Text: prior})
		if len(record.History) > maxFactRevisions {
			record.History = record.History[len(record.History)-maxFactRevisions:]
		}
		lines = append(lines[:found], lines[found+1:]...)
	}
	record.Verification = write.Verification
	if write.Author != "" {
		record.Author = write.Author
	}
	if write.UserRequested != nil {
		record.UserRequested = *write.UserRequested
	}
	return append(lines, encodeFact(formatNote(text, write), record)), false, nil
}

func (m *Manager) RemoveFact(agentID, workspace, reference string) (bool, error) {
	path, err := m.ReferencePath(agentID, workspace, reference)
	if err != nil {
		return false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var kept, removed []string
	for _, line := range strings.Split(strings.TrimRight(normalize(string(data)), "\n"), "\n") {
		plain, fact := splitFact(line)
		if strings.TrimSpace(line) != "" && reference == memoryReference(path, recordID(plain, fact)) {
			removed = append(removed, line)
		} else {
			kept = append(kept, line)
		}
	}
	if len(removed) == 0 {
		return false, nil
	}
	if len(removed) != 1 {
		return false, ErrNoteNotFound
	}
	if err := replaceMemoryFile(path, strings.Join(kept, "\n")+"\n"); err != nil {
		return false, err
	}
	return true, m.rememberRemoved(path, removed)
}

func promptFactLine(note Note, fact factRecord) string {
	text := note.Text
	if fact.Subject != "" && fact.Key != "" {
		text = fact.Subject + " / " + fact.Key + ": " + text
	}
	if note.UntrustedInTurn {
		text += " [untrusted-in-turn: yes]"
	}
	return currentFactLine + text
}

// AgentPromptBlock projects saved user, profile and private notes for inference.
// The session snapshot retains the original dated lines for the Settings view.
func AgentPromptBlock(block string) string {
	lines := strings.Split(block, "\n")
	for i, line := range lines {
		if strings.HasPrefix(line, "- ") && !strings.HasPrefix(line, currentFactLine) {
			lines[i] = promptFactLine(parseNote(line), factRecord{})
		}
	}
	return strings.Join(lines, "\n")
}

func CurrentFactPrompt(block string) string {
	var current []string
	for _, line := range strings.Split(block, "\n") {
		if value, ok := strings.CutPrefix(line, currentFactLine); ok {
			current = append(current, "- "+value)
		}
	}
	if len(current) == 0 {
		return ""
	}
	return "Current saved facts:\n" + strings.Join(current, "\n")
}

func exceedsNoteBudget(lines []string, budget int) bool {
	return budget > 0 && noteTokens(lines) > budget
}

// noteTokens is a layer's size as the budget counts it.
func noteTokens(lines []string) int {
	size := len(lines) - 1
	for _, line := range lines {
		size += utf8.RuneCountInString(visibleMemoryLine(line))
	}
	return (size + 3) / 4
}
