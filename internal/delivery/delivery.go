package delivery

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"harness/internal/chatstore"
	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/frame"
	"harness/internal/session"
	"harness/internal/tools"
)

type Source struct {
	Existing bool   `json:"-"`
	Page     []byte `json:"-"`
	Path     string `json:"path"`
	Bytes    int64  `json:"bytes"`
	Explicit bool   `json:"-"`
	SHA256   string `json:"-"`
}

type Item struct {
	SourcePath    string `json:"source_path"`
	DeliveredPath string `json:"delivered_path,omitempty"`
	ExchangePath  string `json:"exchange_path,omitempty"`
	Bytes         int64  `json:"bytes,omitempty"`
	SHA256        string `json:"sha256,omitempty"`
	Status        string `json:"status"`
	Error         string `json:"error,omitempty"`
}

type Result struct {
	Mode           string `json:"mode"`
	Explicit       bool   `json:"explicit,omitempty"`
	ExchangeFolder string `json:"exchange_folder,omitempty"`
	Items          []Item `json:"items"`
}

type Manager struct {
	Profile     func() string
	Style       func() string
	FolderLabel func(string) string
	bus         *events.Bus
	cfg         func() config.Config
}

func New(bus *events.Bus, cfg func() config.Config) *Manager {
	return &Manager{bus: bus, cfg: cfg}
}

func (m *Manager) Deliver(s *session.Session, runID string, sources []Source) Result {
	cfg := m.cfg()
	result := Result{Mode: cfg.Deliver.Mode, Items: []Item{}}
	if len(sources) == 0 {
		return result
	}
	result.Explicit = true
	if cfg.Deliver.Mode == config.DeliverModeFolder || cfg.Deliver.Mode == config.DeliverModeBoth {
		folder, err := cfg.ResolvedExchangeFolder()
		if err != nil {
			for _, source := range sources {
				result.Items = append(result.Items, Item{SourcePath: source.Path, Status: "failed", Error: err.Error()})
			}
		} else if err := os.MkdirAll(folder, 0o755); err != nil {
			result.ExchangeFolder = folder
			for _, source := range sources {
				result.Items = append(result.Items, Item{SourcePath: source.Path, Status: "failed", Error: fmt.Sprintf("create exchange folder: %v", err)})
			}
		} else {
			result.ExchangeFolder = folder
			for _, source := range sources {
				if item, keep := m.copy(s, folder, source); keep {
					result.Items = append(result.Items, item)
				}
			}
		}
	}
	if m.bus != nil && len(result.Items) > 0 {
		m.bus.Publish(events.New(events.FilesDelivered, s.ID, runID, result))
	}
	return result
}

func ChatKey(id string, created time.Time) string {
	if created.IsZero() {
		return id
	}
	return id + "@" + created.UTC().Format(time.RFC3339Nano)
}
func Page(title string, body []byte) Source {
	title = chatstore.SanitizeName(title)
	for len(title) > 140 {
		_, size := utf8.DecodeLastRuneInString(title)
		title = title[:len(title)-size]
	}
	return Source{Path: title + ".html", Page: body, Explicit: true}
}

func (m *Manager) copy(s *session.Session, folder string, source Source) (Item, bool) {
	workspace, scratch := s.WorkspaceLocation()
	label, _ := s.AutomaticName()
	id := ChatKey(s.ID, s.CreatedAt)
	if source.Page != nil {
		style := ""
		if m.Style != nil {
			style = m.Style()
		}
		source.Page = frame.OfflinePage(strings.TrimSuffix(source.Path, ".html"), style, source.Page)
	}
	group := "Default"
	if !scratch {
		group = filepath.Base(workspace)
		if m.FolderLabel != nil {
			group = m.FolderLabel(workspace)
		}
	}
	item := Item{SourcePath: source.Path, Bytes: source.Bytes, Status: "failed"}
	treeMu.Lock()
	defer treeMu.Unlock()
	r, err := tree(folder, true)
	if err != nil {
		item.Error = fmt.Sprintf("open finished files: %v", err)
		return item, true
	}
	defer r.Close()
	if !scratch && source.Page == nil {
		if !document(source.Path) {
			resolved, err := tools.Resolve(workspace, source.Path)
			if err != nil {
				item.Error = "source is outside the folder"
				return item, true
			}
			st, err := os.Stat(resolved)
			if err != nil {
				item.Error = fmt.Sprintf("inspect source: %v", err)
				return item, true
			}
			if !st.Mode().IsRegular() {
				item.Error = "source is not a regular file"
				return item, true
			}
			return item, false
		}
		if source.Existing {
			var old receipt
			if err := readRecord(r, sourceKey(id, source.Path), &old); os.IsNotExist(err) {
				return item, false
			} else if err != nil {
				item.Error = err.Error()
				return item, true
			}
		}
	}
	h, err := place(r, id, group, label)
	if err != nil {
		item.Error = fmt.Sprintf("prepare finished directory: %v", err)
		return item, true
	}
	return copySource(workspace, r, h.Dir, id, source), true
}

func document(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".txt", ".md", ".rtf", ".pdf", ".doc", ".docx", ".ppt", ".pptx", ".xls", ".xlsx", ".csv", ".tsv", ".ods", ".odt", ".odp", ".png", ".jpg", ".jpeg", ".gif", ".bmp", ".webp", ".tif", ".tiff", ".svg", ".avif", ".html", ".htm", ".xhtml":
		return true
	}
	return false
}

func copySource(workspace string, r *os.Root, dir, id string, source Source) Item {
	item := Item{SourcePath: source.Path, Bytes: source.Bytes, Status: "failed"}
	base := filepath.Base(source.Path)
	identity := source.Path
	var input io.ReadSeeker
	if source.Page != nil {
		input = bytes.NewReader(source.Page)
		item.Bytes = int64(len(source.Page))
		identity = "page:" + source.Path
	} else {
		resolved, err := tools.Resolve(workspace, source.Path)
		if err != nil {
			item.Error = "source is outside the folder"
			return item
		}
		file, err := os.Open(resolved)
		if err != nil {
			item.Error = fmt.Sprintf("open source: %v", err)
			return item
		}
		defer file.Close()
		info, err := file.Stat()
		if err != nil || !info.Mode().IsRegular() {
			item.Error = "source is not a regular file"
			return item
		}
		item.Bytes = info.Size()
		input = file
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, input); err != nil {
		item.Error = fmt.Sprintf("hash source: %v", err)
		return item
	}
	item.SHA256 = fmt.Sprintf("%x", hash.Sum(nil))
	if source.SHA256 != "" && (source.SHA256 != item.SHA256 || source.Bytes != item.Bytes) {
		item.Error = "source changed since the verified write"
		return item
	}
	if _, err := input.Seek(0, io.SeekStart); err != nil {
		item.Error = fmt.Sprintf("rewind source: %v", err)
		return item
	}
	name, status, err := copyInto(r, dir, id, identity, base, input, item.Bytes, item.SHA256)
	if err != nil {
		item.Error = fmt.Sprintf("copy destination: %v", err)
		return item
	}
	if source.Page != nil {
		if err = writeRecord(r, pageKey(id, name), receipt{name, item.SHA256}); err != nil {
			item.Error = fmt.Sprintf("record page: %v", err)
			return item
		}
	}
	item.DeliveredPath, item.ExchangePath, item.Status = filepath.Join(r.Name(), dir, name), name, status
	return item
}

func collisionName(base string, suffix int) string {
	if suffix == 1 {
		return base
	}
	extension := filepath.Ext(base)
	stem := base[:len(base)-len(extension)]
	return fmt.Sprintf("%s-%d%s", stem, suffix, extension)
}

func SortedSources(values map[string]Source) []Source {
	result := make([]Source, 0, len(values))
	for _, value := range values {
		result = append(result, value)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Path < result[j].Path })
	return result
}
