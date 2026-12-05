package events

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	RetainedResultLimit  = 64 << 20
	RetainedChatLimit    = 128 << 20
	RetainedInstallLimit = 512 << 20
	RetainedResultAge    = 30 * 24 * time.Hour
	retainedFileLimit    = 4096
)

var ErrRetainedUnavailable = errors.New("saved tool result unavailable: expired, missing or invalid")

// RetainedResults owns immutable spill files and their quotas across profiles.
// The committed filenames are the persistent index. A restart never needs to
// read prompt history to reconstruct accounting or to trust a naked offset.
type RetainedResults struct {
	root      string
	mu        sync.Mutex
	files     map[string]retainedFile
	chats     map[string]int64
	bytes     int64
	nextSweep time.Time
	now       func() time.Time
	resultMax int64
	chatMax   int64
	totalMax  int64
}

type retainedFile struct {
	chat    string
	bytes   int64
	expires time.Time
}

type RetainedUsage struct {
	Bytes        int64 `json:"retained_result_bytes"`
	PerResult    int64 `json:"retained_result_limit_bytes"`
	PerChat      int64 `json:"retained_chat_limit_bytes"`
	Installation int64 `json:"retained_install_limit_bytes"`
	Days         int   `json:"retained_result_days"`
}

func NewRetainedResults(data string) *RetainedResults {
	return &RetainedResults{
		root: filepath.Join(data, "retained-results"),
		now:  time.Now, resultMax: RetainedResultLimit, chatMax: RetainedChatLimit, totalMax: RetainedInstallLimit,
	}
}

// The store is initialized lazily so installations with no spilled results do
// not create storage, and a denied store cannot prevent opening a chat.
func (s *RetainedResults) refresh(now time.Time) error {
	if s.files == nil {
		if err := s.open(); err != nil {
			return err
		}
	}
	if !s.nextSweep.IsZero() && now.Before(s.nextSweep) {
		return nil
	}
	s.nextSweep = now.Add(time.Hour)
	for path, item := range s.files {
		if !now.Before(item.expires) {
			if err := s.remove(path, item); err != nil {
				s.nextSweep = time.Time{}
				return err
			}
		}
	}
	return nil
}

func (s *RetainedResults) open() (err error) {
	s.files, s.chats = make(map[string]retainedFile), make(map[string]int64)
	defer func() {
		if err != nil {
			s.files, s.chats, s.bytes = nil, nil, 0
		}
	}()
	if err := ensureResultDirectory(s.root); err != nil {
		return err
	}
	profiles, err := os.ReadDir(s.root)
	if err != nil {
		return err
	}
	for _, profile := range profiles {
		if !profile.IsDir() || !validResultDigest(profile.Name()) {
			continue
		}
		profileDir := filepath.Join(s.root, profile.Name())
		chats, err := os.ReadDir(profileDir)
		if err != nil {
			return err
		}
		for _, chat := range chats {
			if !chat.IsDir() || !validRetainedChat(chat.Name()) {
				continue
			}
			dir := filepath.Join(profileDir, chat.Name())
			entries, err := os.ReadDir(dir)
			if err != nil {
				return err
			}
			for _, entry := range entries {
				name := entry.Name()
				if !entry.Type().IsRegular() {
					continue
				}
				path := filepath.Join(dir, name)
				pending, staged := strings.CutPrefix(name, ".pending-")
				if _, err := strconv.ParseUint(pending, 10, 32); staged && err == nil {
					if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
						return err
					}
					continue
				}
				if !validResultDigest(strings.TrimSuffix(name, ".spill")) || !strings.HasSuffix(name, ".spill") {
					continue
				}
				info, err := entry.Info()
				if err != nil {
					return err
				}
				item := retainedFile{dir, info.Size(), info.ModTime().Add(RetainedResultAge)}
				s.files[path] = item
				s.chats[dir] += item.bytes
				s.bytes += item.bytes
			}
			if s.chats[dir] == 0 {
				_ = os.Remove(dir)
			}
		}
		_ = os.Remove(profileDir)
	}
	return nil
}

func ensureResultDirectory(path string) error {
	if err := os.Mkdir(path, 0o700); err != nil && !os.IsExist(err) {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("retained results directory is not a plain directory")
	}
	return nil
}

func resultDigest(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func resultHash(profile, chat string) hash.Hash {
	// The caller adds the content to the same hash without duplicating it.
	hash := sha256.New()
	_, _ = io.WriteString(hash, profile)
	_, _ = io.WriteString(hash, "\x00")
	_, _ = io.WriteString(hash, chat)
	_, _ = io.WriteString(hash, "\x00")
	return hash
}

func validResultDigest(value string) bool {
	if len(value) != 64 || strings.ToLower(value) != value {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func (s *RetainedResults) chatDirectory(profile, chat string) string {
	return filepath.Join(s.root, resultDigest(profile), chat)
}

func validRetainedChat(chat string) bool {
	return filepath.IsLocal(chat) && filepath.Base(chat) == chat && chat != "."
}

func (s *RetainedResults) Save(profile, chat, content string) (string, error) {
	if !validRetainedChat(chat) {
		return "", errors.New("retained result has no chat identity")
	}
	size := int64(len(content))
	if size == 0 || size > s.resultMax {
		return "", errors.New("tool result exceeds the per-result byte limit")
	}
	hash := resultHash(profile, chat)
	_, _ = io.WriteString(hash, content)
	sum := hex.EncodeToString(hash.Sum(nil))
	id := sum + "/" + strconv.FormatInt(size, 10)
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if err := s.refresh(now); err != nil {
		return "", errors.New("retained result storage could not be maintained")
	}
	dir := s.chatDirectory(profile, chat)
	path := filepath.Join(dir, sum+".spill")
	if old, ok := s.files[path]; ok {
		if now.Before(old.expires) {
			return id, nil
		}
		if err := s.remove(path, old); err != nil {
			return "", errors.New("expired result could not be reclaimed")
		}
	}
	if size > s.chatMax-s.chats[dir] {
		return "", errors.New("retained result exceeds the chat quota")
	}
	if size > s.totalMax-s.bytes || len(s.files) >= retainedFileLimit {
		return "", errors.New("retained result exceeds the installation quota")
	}
	for _, folder := range []string{filepath.Dir(dir), dir} {
		if err := ensureResultDirectory(folder); err != nil {
			return "", errors.New("retained result storage could not be opened")
		}
	}
	stage, err := os.CreateTemp(dir, ".pending-")
	if err != nil {
		return "", errors.New("retained result could not be staged")
	}
	defer os.Remove(stage.Name())
	_, writeErr := stage.WriteString(content)
	syncErr := stage.Sync()
	closeErr := stage.Close()
	if errors.Join(writeErr, syncErr, closeErr) != nil {
		return "", errors.New("retained result could not be written")
	}
	if err := os.Rename(stage.Name(), path); err != nil {
		return "", errors.New("retained result could not be published")
	}
	s.files[path] = retainedFile{dir, size, now.Add(RetainedResultAge)}
	s.chats[dir] += size
	s.bytes += size
	return id, nil
}

// locate is called with the store locked, so a reclaim cannot remove the
// file between the index and filesystem checks.
func (s *RetainedResults) locate(profile, chat, id string) (path, digest string, info os.FileInfo, err error) {
	digest, sizeText, ok := strings.Cut(id, "/")
	size, err := strconv.ParseInt(sizeText, 10, 32)
	if !validRetainedChat(chat) || !ok || !validResultDigest(digest) || err != nil || size < 1 || size > s.resultMax {
		return "", "", nil, ErrRetainedUnavailable
	}
	if err := s.refresh(s.now()); err != nil {
		return "", "", nil, ErrRetainedUnavailable
	}
	path = filepath.Join(s.chatDirectory(profile, chat), digest+".spill")
	item, ok := s.files[path]
	if !ok || item.bytes != size || !s.now().Before(item.expires) {
		return "", "", nil, ErrRetainedUnavailable
	}
	info, err = os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() != size {
		return "", "", nil, ErrRetainedUnavailable
	}
	return path, digest, info, nil
}

// Available checks the scoped index, expiry and file shape. Read still checks
// the digest before it returns any data.
func (s *RetainedResults) Available(profile, chat, id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, _, _, err := s.locate(profile, chat, id)
	return err == nil
}

func (s *RetainedResults) Read(profile, chat, id string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	path, digest, info, err := s.locate(profile, chat, id)
	if err != nil {
		return nil, err
	}
	size := info.Size()
	file, err := os.Open(path)
	if err != nil {
		return nil, ErrRetainedUnavailable
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) || opened.Size() != size {
		return nil, ErrRetainedUnavailable
	}
	content := make([]byte, size)
	if _, err := file.ReadAt(content, 0); err != nil {
		return nil, ErrRetainedUnavailable
	}
	hash := resultHash(profile, chat)
	_, _ = hash.Write(content)
	if hex.EncodeToString(hash.Sum(nil)) != digest {
		return nil, ErrRetainedUnavailable
	}
	return content, nil
}

func (s *RetainedResults) DeleteChat(profile, chat string) error {
	if !validRetainedChat(chat) {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.refresh(s.now()); err != nil {
		return err
	}
	dir := s.chatDirectory(profile, chat)
	for path, item := range s.files {
		if item.chat == dir {
			if err := s.remove(path, item); err != nil {
				return err
			}
		}
	}
	return nil
}

// ReclaimUnjournaled is used before restoring a quiescent profile. Its journal
// and pending flight are the only owner records; files beside either record
// are irrelevant. A failure to inspect ownership protects the result.
func (s *RetainedResults) ReclaimUnjournaled(profile string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.refresh(s.now()); err != nil {
		return err
	}
	profileDir := filepath.Join(s.root, resultDigest(profile))
	for path, item := range s.files {
		if filepath.Dir(item.chat) != profileDir {
			continue
		}
		id := filepath.Base(item.chat)
		_, journal := os.Lstat(filepath.Join(profile, id+".jsonl"))
		_, flight := os.Lstat(PendingChatPath(profile, id))
		if os.IsNotExist(journal) && os.IsNotExist(flight) {
			if err := s.remove(path, item); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *RetainedResults) remove(path string, item retainedFile) error {
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove retained result: %w", err)
	}
	delete(s.files, path)
	s.chats[item.chat] -= item.bytes
	if s.chats[item.chat] == 0 {
		delete(s.chats, item.chat)
		_ = os.Remove(item.chat)
		_ = os.Remove(filepath.Dir(item.chat))
	}
	s.bytes -= item.bytes
	return nil
}

func (s *RetainedResults) Usage() (RetainedUsage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	err := s.refresh(s.now())
	return RetainedUsage{s.bytes, s.resultMax, s.chatMax, s.totalMax, int(RetainedResultAge / (24 * time.Hour))}, err
}
