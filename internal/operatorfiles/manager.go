package operatorfiles

import (
	"context"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"harness/internal/chatstore"
	"harness/internal/config"
	"harness/internal/events"
	workspaceinfo "harness/internal/workspace"
)

type Status struct {
	Root             string   `json:"root"`
	AttachmentsPath  string   `json:"attachments_path"`
	AttachmentFiles  int      `json:"attachment_files"`
	AttachmentBytes  int64    `json:"attachment_bytes"`
	InstructionDir   string   `json:"instruction_dir,omitempty"`
	InstructionFile  string   `json:"instruction_file,omitempty"`
	InstructionFound []string `json:"instruction_found"`
}

type Manager struct {
	root, logDir string
	cfg          func() config.Config
	publish      func(events.Event)
	now          func() time.Time
	mu           sync.Mutex
}

func New(root, logDir string, cfg func() config.Config) *Manager {
	return &Manager{root: filepath.Clean(root), logDir: filepath.Clean(logDir), cfg: cfg, now: time.Now}
}

func (m *Manager) SetEventPublisher(publish func(events.Event)) { m.publish = publish }
func (m *Manager) SetRoot(root, logDir string) {
	m.mu.Lock()
	m.root, m.logDir = filepath.Clean(root), filepath.Clean(logDir)
	m.mu.Unlock()
}

func (m *Manager) Root() string            { return m.root }
func (m *Manager) AttachmentsPath() string { return filepath.Join(m.root, "attachments") }

func (m *Manager) Ensure() error {
	if err := os.MkdirAll(m.AttachmentsPath(), 0o700); err != nil {
		return fmt.Errorf("create user attachments: %w", err)
	}
	return nil
}

// StorageUsage reads only file metadata, on demand from the Storage page.
func (m *Manager) StorageUsage(ctx context.Context) (chatBytes, logBytes int64, err error) {
	m.mu.Lock()
	chats, logs := filepath.Join(m.root, "chats"), m.logDir
	m.mu.Unlock()
	if chatBytes, err = storageBytes(ctx, chats); err != nil {
		return 0, 0, fmt.Errorf("measure chats: %w", err)
	}
	if logBytes, err = storageBytes(ctx, logs); err != nil {
		return 0, 0, fmt.Errorf("measure logs: %w", err)
	}
	return chatBytes, logBytes, nil
}

func storageBytes(ctx context.Context, root string) (int64, error) {
	var total int64
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if os.IsNotExist(walkErr) {
			return nil
		}
		if walkErr != nil || !entry.Type().IsRegular() {
			return walkErr
		}
		info, err := entry.Info()
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.Mode().IsRegular() {
			total += info.Size()
		}
		return nil
	})
	return total, err
}

func (m *Manager) Status(dir string) (Status, error) {
	result := Status{Root: m.root, AttachmentsPath: m.AttachmentsPath(), InstructionDir: dir, InstructionFound: []string{}}
	entries, err := os.ReadDir(m.AttachmentsPath())
	if err != nil && !os.IsNotExist(err) {
		return result, err
	}
	for _, entry := range entries {
		if info, infoErr := entry.Info(); infoErr == nil && info.Mode().IsRegular() {
			result.AttachmentFiles++
			result.AttachmentBytes += info.Size()
		}
	}
	if strings.TrimSpace(dir) != "" {
		abs, _, canonicalErr := workspaceinfo.Canonical(dir)
		if canonicalErr != nil {
			return result, canonicalErr
		}
		result.InstructionDir = abs
		for _, name := range []string{"AGENT_B.md", "AGENTS.md", "CLAUDE.md"} {
			if regular(filepath.Join(abs, name)) {
				result.InstructionFound = append(result.InstructionFound, name)
			}
		}
		if len(result.InstructionFound) > 0 {
			result.InstructionFile = result.InstructionFound[0]
		}
	}
	return result, nil
}

func (m *Manager) EmptyAttachments() (int, int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	entries, err := os.ReadDir(m.AttachmentsPath())
	if os.IsNotExist(err) {
		return 0, 0, nil
	}
	if err != nil {
		return 0, 0, err
	}
	files, bytes := 0, int64(0)
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		path := filepath.Join(m.AttachmentsPath(), entry.Name())
		info, infoErr := os.Stat(path)
		if infoErr != nil || !info.Mode().IsRegular() {
			continue
		}
		if err := os.Remove(path); err != nil {
			return files, bytes, err
		}
		files++
		bytes += info.Size()
	}
	return files, bytes, nil
}

func (m *Manager) Adopt(dir string, cleanup bool) (string, []string, error) {
	abs, _, err := workspaceinfo.Canonical(dir)
	if err != nil {
		return "", nil, err
	}
	destination := filepath.Join(abs, "AGENT_B.md")
	if regular(destination) {
		return "", nil, fmt.Errorf("AGENT_B.md already exists; existing files were left untouched")
	}
	sources := []string{}
	for _, name := range []string{"AGENTS.md", "CLAUDE.md"} {
		path := filepath.Join(abs, name)
		if regular(path) {
			sources = append(sources, path)
		}
	}
	if len(sources) == 0 {
		return "", nil, fmt.Errorf("no AGENTS.md or CLAUDE.md to adopt")
	}
	parts := []string{}
	for _, source := range sources {
		data, readErr := os.ReadFile(source)
		if readErr != nil {
			return "", nil, readErr
		}
		if len(sources) == 1 {
			parts = append(parts, string(data))
		} else {
			parts = append(parts, "## From "+filepath.Base(source)+"\n\n"+strings.TrimSpace(string(data)))
		}
	}
	content := strings.Join(parts, "\n\n")
	if len(sources) > 1 {
		content = "# Repository instructions\n\n" + content + "\n"
	}
	file, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", nil, err
	}
	_, writeErr := file.WriteString(content)
	if closeErr := file.Close(); writeErr == nil {
		writeErr = closeErr
	}
	if writeErr != nil {
		_ = os.Remove(destination)
		return "", nil, writeErr
	}
	removed := []string{}
	if cleanup {
		for _, source := range sources {
			if err := os.Remove(source); err != nil {
				return destination, removed, err
			}
			removed = append(removed, filepath.Base(source))
		}
	}
	return destination, removed, nil
}

var privatePhoneLog = regexp.MustCompile(`^phone-[a-f0-9]{8}\.log(\.1)?$`)

func (m *Manager) ApplyRetention() ([]string, error) {
	days := m.cfg().OperatorFiles.LogRetentionDays
	if days <= 0 {
		return nil, nil
	}
	if err := assertRetentionRoot(m.logDir); err != nil {
		if os.IsNotExist(err) {
			return []string{}, nil
		}
		return nil, err
	}
	entries, err := os.ReadDir(m.logDir)
	if os.IsNotExist(err) {
		return []string{}, nil
	}
	if err != nil {
		return nil, err
	}
	cutoff := m.now().Add(-time.Duration(days) * 24 * time.Hour)
	candidates := []string{}
	for _, entry := range entries {
		// Type() is the Lstat mode: a link named *.jsonl is never followed.
		if !entry.Type().IsRegular() || strings.EqualFold(entry.Name(), "evidence") || (!strings.HasSuffix(strings.ToLower(entry.Name()), ".jsonl") && !privatePhoneLog.MatchString(entry.Name())) {
			continue
		}
		info, infoErr := entry.Info()
		if infoErr != nil || !info.ModTime().Before(cutoff) {
			continue
		}
		candidates = append(candidates, filepath.Join(m.logDir, entry.Name()))
	}
	sort.Strings(candidates)
	removed, removeErr := events.DeleteOperationalPaths(candidates)
	if len(removed) > 0 && m.publish != nil {
		files := make([]string, 0, len(removed))
		for _, path := range removed {
			if !privatePhoneLog.MatchString(filepath.Base(path)) {
				files = append(files, filepath.Base(path))
			}
		}
		m.publish(events.New(events.LogRetention, "", "", map[string]any{"days": days, "files": files, "count": len(removed)}))
	}
	return removed, removeErr
}

// assertRetentionRoot is checked before retention deletes anything: the log
// directory must be absolute, not a volume root, and a real directory rather
// than a junction or symbolic link, so a misconfigured root can never point the
// pruner at another tree.
func assertRetentionRoot(dir string) error {
	if !filepath.IsAbs(dir) {
		return fmt.Errorf("retention refused: log directory is not absolute: %q", dir)
	}
	clean := filepath.Clean(dir)
	if clean == filepath.Clean(filepath.VolumeName(clean)+string(filepath.Separator)) {
		return fmt.Errorf("retention refused: log directory is a volume root: %s", clean)
	}
	info, err := os.Lstat(clean)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || info.Mode()&os.ModeIrregular != 0 || !info.IsDir() {
		return fmt.Errorf("retention refused: log directory is not a plain directory: %s", clean)
	}
	return nil
}

func (m *Manager) RunRetention(ctx context.Context) {
	ticker := time.NewTicker(24 * time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_, _ = m.ApplyRetention()
		}
	}
}

func oneLine(value string) string { return strings.Join(strings.Fields(value), " ") }
func regular(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// DELETE DELETES, including what earlier versions left. Deleting a
// chat used to write its transcript to <profile>\chats\<name>-<8 hex>\<date>-<name>.md,
// beside the live chat store. Once per profile these are removed, and only these:
// the folder pattern, the file pattern and the header that export wrote must all
// match, so a live chat's folder or a file someone made is never touched.
var (
	exportFolder = regexp.MustCompile(`-[0-9a-f]{8}$`)
	exportFile   = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}-.+\.md$`)
)

// SweepChatExports removes past chat exports under each profile root and returns
// how many files went. A profile already swept is skipped.
func SweepChatExports(profileRoots []string) (int, error) {
	removed, swept := 0, 0
	defer func() {
		if swept > 0 {
			log.Printf("chat export sweep: removed %d file(s) from %d profile(s)", removed, swept)
		}
	}()
	for _, root := range profileRoots {
		marker := filepath.Join(root, "chat-export-sweep.done")
		if _, err := os.Stat(marker); err == nil {
			continue
		}
		folders, err := os.ReadDir(filepath.Join(root, "chats"))
		if err != nil && !os.IsNotExist(err) {
			return removed, err
		}
		for _, folder := range folders {
			if !folder.IsDir() || !exportFolder.MatchString(folder.Name()) {
				continue
			}
			dir := filepath.Join(root, "chats", folder.Name())
			files, _ := os.ReadDir(dir)
			for _, file := range files {
				if path := filepath.Join(dir, file.Name()); !file.IsDir() && exportFile.MatchString(file.Name()) && chatExport(path) && os.Remove(path) == nil {
					removed++
				}
			}
			_ = os.Remove(dir) // only when nothing else is in it
		}
		if err := os.WriteFile(marker, []byte("chat exports swept by item 2py\n"), 0o600); err != nil {
			return removed, err
		}
		swept++
	}
	return removed, nil
}

// MigrateSkillDrafts moves the pre-2xo per-chat drafts into the operator's
// Agent_b folder once. A collision is evidence, never permission to overwrite.
func (m *Manager) MigrateSkillDrafts(profileRoot, operatorRoot string) (int, int, error) {
	marker := filepath.Join(profileRoot, "skill-drafts-v1.done")
	if _, err := os.Stat(marker); err == nil {
		return 0, 0, nil
	} else if !os.IsNotExist(err) {
		return 0, 0, err
	}
	entries, err := chatstore.New(filepath.Join(profileRoot, "chats")).Scan()
	if err != nil {
		return 0, 0, err
	}
	destinationRoot := filepath.Join(operatorRoot, "skills")
	if err := os.MkdirAll(destinationRoot, 0o700); err != nil {
		return 0, 0, err
	}
	moved, left := []string{}, []string{}
	for _, entry := range entries {
		proposalRoot := filepath.Join(entry.Path, "skill-proposals")
		drafts, readErr := os.ReadDir(proposalRoot)
		if os.IsNotExist(readErr) {
			continue
		}
		if readErr != nil {
			left = append(left, proposalRoot+" (unreadable)")
			continue
		}
		for _, draft := range drafts {
			if !draft.IsDir() {
				continue
			}
			source := filepath.Join(proposalRoot, draft.Name())
			destination := filepath.Join(destinationRoot, draft.Name())
			if _, statErr := os.Stat(filepath.Join(profileRoot, "skills", draft.Name())); statErr == nil {
				left = append(left, source+" (already imported)")
				continue
			}
			if _, statErr := os.Stat(destination); statErr == nil || !os.IsNotExist(statErr) {
				left = append(left, source+" (destination exists)")
				continue
			}
			if _, statErr := os.Stat(filepath.Join(source, "SKILL.md")); statErr != nil {
				left = append(left, source+" (SKILL.md unreadable)")
				continue
			}
			if renameErr := os.Rename(source, destination); renameErr != nil {
				left = append(left, source+" ("+oneLine(renameErr.Error())+")")
				continue
			}
			moved = append(moved, source+" -> "+destination)
		}
		_ = os.Remove(proposalRoot)
	}
	if len(moved)+len(left) > 0 {
		parts := []string{}
		if len(moved) > 0 {
			parts = append(parts, "moved "+strings.Join(moved, "; "))
		}
		if len(left) > 0 {
			parts = append(parts, "left "+strings.Join(left, "; "))
		}
		log.Printf("skill drafts: %s", strings.Join(parts, "; "))
	}
	if err := os.WriteFile(marker, []byte("skill drafts migrated by item 2xo\n"), 0o600); err != nil {
		return len(moved), len(left), err
	}
	return len(moved), len(left), nil
}

// chatExport reports whether a file starts with the header the old export wrote.
func chatExport(path string) bool {
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	head := make([]byte, 4096)
	n, _ := file.Read(head)
	text := string(head[:n])
	return strings.HasPrefix(text, "# ") && strings.Contains(text, "\n\n- chat: `") && strings.Contains(text, "\n- closed: ") && strings.Contains(text, "\n## Transcript\n")
}
