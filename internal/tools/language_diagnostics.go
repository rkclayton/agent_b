package tools

import (
	"encoding/json"
	"fmt"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const diagnosticOutputLimit = 1 << 20

type languageDiagnostics struct {
	shell               *Shell
	mu                  sync.Mutex
	commands            map[string][]string
	servers             map[string]*languageServer
	timeout, cold, idle time.Duration
	done                chan struct{}
	closeOnce           sync.Once
	managedRoot         string
	ignore              []string
	scope               string
}

type languageServer struct {
	lifecycle    sync.Mutex
	gate         chan struct{}
	dead         chan struct{}
	stopOnce     sync.Once
	process      runningShellProcess
	output       *lockedBuffer
	cursor       int64
	pending      string
	last         time.Time
	nextID       int
	inUse        int
	documents    map[string]lspDocument
	ready        bool
	encoding     string
	capabilities map[string]json.RawMessage
	syncKind     int
	root         string
	label        string
	indexing     map[string]bool
	observed     map[string]lspFileStamp
	invalidFrame bool
}

type lspMessage struct {
	ID     any             `json:"id"`
	Method string          `json:"method"`
	Result json.RawMessage `json:"result"`
	Params json.RawMessage `json:"params"`
	Error  *lspError       `json:"error"`
}

type lspQueryStatus int

const (
	lspQueryOK lspQueryStatus = iota
	lspQueryMissing
	lspQueryTimeout
	lspQueryUnsupported
	lspQueryStartup
	lspQueryFailed
	lspQueryBusy
	lspQueryCanceled
	lspQueryBadPosition
)

type lspDiagnostic struct {
	Range struct {
		Start struct {
			Line      int `json:"line"`
			Character int `json:"character"`
		} `json:"start"`
	} `json:"range"`
	Severity int    `json:"severity"`
	Message  string `json:"message"`
}

func NewLanguageDiagnostics(shell *Shell, commands map[string][]string) *languageDiagnostics {
	m := &languageDiagnostics{shell: shell, commands: commands, servers: map[string]*languageServer{}, timeout: 3 * time.Second, cold: 12 * time.Second, idle: 10 * time.Minute, done: make(chan struct{})}
	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				m.ReapIdle()
			case <-m.done:
				return
			}
		}
	}()
	return m
}

func (s *languageServer) next(accept func(lspMessage) bool) (lspMessage, bool) {
	chunk, base, next := s.output.Read(s.cursor)
	if base > s.cursor {
		s.pending, s.invalidFrame = "", true
		return lspMessage{}, false
	}
	s.cursor = next
	s.pending += chunk
	if len(s.pending) > diagnosticOutputLimit {
		s.pending, s.invalidFrame = "", true
		return lspMessage{}, false
	}
	for {
		head := strings.Index(s.pending, "\r\n\r\n")
		if head < 0 {
			return lspMessage{}, false
		}
		length := -1
		for _, line := range strings.Split(s.pending[:head], "\r\n") {
			if strings.HasPrefix(strings.ToLower(line), "content-length:") {
				length, _ = strconv.Atoi(strings.TrimSpace(strings.SplitN(line, ":", 2)[1]))
			}
		}
		if length < 0 {
			s.pending = s.pending[head+4:]
			continue
		}
		if length > diagnosticOutputLimit {
			s.invalidFrame = true
			return lspMessage{}, false
		}
		if len(s.pending) < head+4+length {
			return lspMessage{}, false
		}
		body := s.pending[head+4 : head+4+length]
		s.pending = s.pending[head+4+length:]
		var message lspMessage
		if json.Unmarshal([]byte(body), &message) == nil && accept(message) {
			return message, true
		}
	}
}

func formatDiagnostics(values []lspDiagnostic) string {
	if len(values) == 0 {
		return ""
	}
	limit := min(20, len(values))
	lines := make([]string, 0, limit+2)
	lines = append(lines, "diagnostics:")
	for _, value := range values[:limit] {
		severity := map[int]string{1: "error", 2: "warning", 3: "information", 4: "hint"}[value.Severity]
		if severity == "" {
			severity = "diagnostic"
		}
		message := strings.Join(strings.Fields(value.Message), " ")
		lines = append(lines, fmt.Sprintf("%d:%d %s %s", value.Range.Start.Line+1, value.Range.Start.Character+1, severity, message))
	}
	if rest := len(values) - limit; rest > 0 {
		lines = append(lines, fmt.Sprintf("%d more", rest))
	}
	return strings.Join(lines, "\n")
}

func fileURI(path string) string {
	absolute, _ := filepath.Abs(path)
	path = filepath.ToSlash(absolute)
	if filepath.VolumeName(absolute) != "" && !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return (&url.URL{Scheme: "file", Path: path}).String()
}
func languageID(path string) string {
	return map[string]string{".go": "go", ".ts": "typescript", ".tsx": "typescriptreact", ".js": "javascript", ".jsx": "javascriptreact", ".py": "python", ".cs": "csharp", ".rs": "rust"}[strings.ToLower(filepath.Ext(path))]
}
func numericID(value any) int {
	if number, ok := value.(float64); ok {
		return int(number)
	}
	return -1
}
