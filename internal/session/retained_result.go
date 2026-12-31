package session

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"harness/internal/events"
)

const RetainedResultBytes = events.RetainedResultLimit
const retainedResultPrefix = SavedToolResultDir + "/v1/"
const immutableResultPrefix = SavedToolResultDir + "/v2/"

var ErrRetainedResultUnavailable = events.ErrRetainedUnavailable

func (s *Session) RecoveryRecordDirectory() string {
	if s.toolResultDirectory != "" {
		return s.toolResultDirectory
	}
	if !s.Scratch {
		return s.ToolResultDirectory()
	}
	return ""
}

func IsRetainedResultPath(path string) bool {
	clean := filepath.ToSlash(filepath.Clean(filepath.FromSlash(path)))
	return strings.HasPrefix(strings.ToLower(clean), SavedToolResultDir+"/")
}

func (s *Session) retainedDigest(content []byte) string {
	hash := sha256.New()
	_, _ = hash.Write([]byte("agentb retained result v1\x00" + s.ID + "\x00"))
	_, _ = hash.Write(content)
	return fmt.Sprintf("%x", hash.Sum(nil))
}

func (s *Session) RetainedResultID(path string, offset int, content string) string {
	if IsImmutableResultID(path) {
		return path
	}
	return fmt.Sprintf("%s%s/%d/%d/%s", retainedResultPrefix, filepath.Base(path), offset, len(content), s.retainedDigest([]byte(content)))
}

func IsImmutableResultID(path string) bool { return strings.HasPrefix(path, immutableResultPrefix) }

func (s *Session) SaveRetainedResult(content string) (path string, managed bool, err error) {
	if s.retainedResults == nil {
		return "", false, nil
	}
	id, err := s.retainedResults.Save(s.resultNamespace(), s.ID, content)
	if err != nil {
		return "", true, err
	}
	return immutableResultPrefix + id, true, nil
}

// FileResult changes only the answered tool message. The durable chat event keeps the original.
func (s *Session) FileResult(m events.Message, path, line string, tokens int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.Messages) - 1; i >= s.scheduledMessageFloor; i-- {
		item := &s.Messages[i]
		if item.ID != m.ID {
			continue
		}
		if item.Role != "tool" || item.Elided || item.ToolCallID != m.ToolCallID || item.Content != m.Content {
			return false
		}
		item.Content, item.Filed, item.Tokens, item.Estimated, item.Elided = line, path, tokens, true, true
		return true
	}
	return false
}

func (s *Session) FiledResult(id, name string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.Messages) - 1; i >= 0; i-- {
		m := &s.Messages[i]
		if m.ID == id && m.Name == name && m.Role == "tool" {
			return m.Filed, m.UserAttachmentRead && m.Name == "read_file"
		}
	}
	return "", false
}

func (s *Session) resultNamespace() string {
	return filepath.Dir(filepath.Dir(s.toolResultDirectory))
}

func (s *Session) RetainedResultAvailable(id string) bool {
	if tail, ok := strings.CutPrefix(id, immutableResultPrefix); ok {
		return s.retainedResults != nil && s.retainedResults.Available(s.resultNamespace(), s.ID, tail)
	}
	_, _, _, _, err := s.locateLegacyResult(id)
	return err == nil
}

// ReadRetainedResult verifies one stored record. It never exposes adjacent
// records from the segment or treats an unverified legacy offset as a result.
func (s *Session) ReadRetainedResult(id string) ([]byte, error) {
	if tail, ok := strings.CutPrefix(id, immutableResultPrefix); ok {
		if s.retainedResults == nil {
			return nil, events.ErrRetainedUnavailable
		}
		return s.retainedResults.Read(s.resultNamespace(), s.ID, tail)
	}
	path, offset, size, info, err := s.locateLegacyResult(id)
	if err != nil {
		return nil, err
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, ErrRetainedResultUnavailable
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return nil, ErrRetainedResultUnavailable
	}
	content := make([]byte, size)
	if _, err := file.ReadAt(content, int64(offset-1)); err != nil || s.retainedDigest(content) != id[len(id)-64:] {
		return nil, ErrRetainedResultUnavailable
	}
	return content, nil
}

func (s *Session) locateLegacyResult(id string) (string, int, int, os.FileInfo, error) {
	tail, ok := strings.CutPrefix(id, retainedResultPrefix)
	if !ok || len(tail) > 128 {
		return "", 0, 0, nil, ErrRetainedResultUnavailable
	}
	part := strings.Split(tail, "/")
	if len(part) != 4 || (part[0] != "results-1.txt" && part[0] != "results-2.txt") || len(part[3]) != 64 {
		return "", 0, 0, nil, ErrRetainedResultUnavailable
	}
	offset, offsetErr := strconv.Atoi(part[1])
	size, sizeErr := strconv.Atoi(part[2])
	if offsetErr != nil || sizeErr != nil || offset < 1 || size < 1 || offset > RetainedResultBytes || size > RetainedResultBytes-offset+1 {
		return "", 0, 0, nil, ErrRetainedResultUnavailable
	}
	path := filepath.Join(s.ToolResultDirectory(), part[0])
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() < int64(offset-1+size) {
		return "", 0, 0, nil, ErrRetainedResultUnavailable
	}
	return path, offset, size, info, nil
}
