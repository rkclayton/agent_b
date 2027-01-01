package tools

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"harness/internal/attachment"
	"harness/internal/config"
	"harness/internal/session"
	"harness/internal/skills"
)

type ReadFile struct {
	mu     sync.RWMutex
	cfg    config.ReadFileTool
	maxZIP int64
}

func NewReadFile(cfg config.ReadFileTool) *ReadFile { return &ReadFile{cfg: cfg, maxZIP: 8 << 20} }
func (*ReadFile) Name() string                      { return "read_file" }
func (*ReadFile) Description() string {
	return "Read a large UTF-8 file a range of numbered lines at a time. Continue at next_line, or pass returned next_offset as offset to advance. Use a saved result ID or <archive>.zip/<member>."
}

type compactionReadKey struct{}
type attachmentReadKey struct{}

func verifyAttachmentRead(detail *CallDetail, s *session.Session, resolved string, zipped bool, data []byte) {
	if detail == nil {
		return
	}
	expected, attachmentPath := s.AttachmentDigest(resolved)
	if !attachmentPath {
		return
	}
	digest := sha256.Sum256(data)
	if !zipped && expected == hex.EncodeToString(digest[:]) {
		detail.Metadata = map[string]any{"user_attachment_read": true}
	} else {
		detail.Untrusted = true
	}
}

// WithCompactionRead restricts automatic refresh to bounded, ordinary workspace files.
func WithCompactionRead(ctx context.Context) context.Context {
	return context.WithValue(ctx, compactionReadKey{}, true)
}
func (r *ReadFile) Schema() map[string]any {
	return r.SchemaForWindow(0)
}
func (r *ReadFile) limits(window int) config.ReadFileTool {
	cfg := r.config()
	cfg.DefaultLimit = config.ContextToolLimit(cfg.DefaultLimit, 16<<10, window)
	cfg.MaxLimit = config.ContextToolLimit(cfg.MaxLimit, 64<<10, window)
	return cfg
}
func (r *ReadFile) SchemaForWindow(nctx int) map[string]any {
	cfg := r.limits(nctx)
	defaultLimit := min(cfg.DefaultLimit, cfg.MaxLimit)
	window := map[string]any{"type": "object", "properties": map[string]any{"label": map[string]any{"type": "string", "description": "Short result label"}, "offset": map[string]any{"type": "integer", "description": "One-based byte offset", "default": 1}, "limit": map[string]any{"type": "integer", "description": "Maximum bytes", "default": defaultLimit, "maximum": cfg.MaxLimit}, "line": map[string]any{"type": "integer", "description": "One-based starting line", "minimum": 1}, "lines": map[string]any{"type": "integer", "description": "Maximum lines", "default": 200, "minimum": 1, "maximum": 2000}}}
	return map[string]any{"type": "object", "properties": map[string]any{
		"path":               map[string]any{"description": "File to read, absolute or relative to the working folder, or a local capture:/ result path.", "type": "string"},
		"offset":             map[string]any{"type": "integer", "description": "One-based byte offset; byte mode only", "default": 1},
		"limit":              map[string]any{"type": "integer", "description": "Maximum bytes to return; byte mode only", "default": defaultLimit, "maximum": cfg.MaxLimit},
		"line":               map[string]any{"type": "integer", "description": "One-based starting line; line mode only", "minimum": 1},
		"lines":              map[string]any{"type": "integer", "description": "Maximum lines to return; line mode only, from line 1 when line is absent", "default": 200, "minimum": 1, "maximum": 2000},
		"windows":            map[string]any{"type": "array", "description": "Multiple reads. Put selectors inside each window and omit top-level offset, limit, line and lines. Example [{\"line\":1,\"lines\":10}].", "items": window, "minItems": 1, "maxItems": 32},
		"visualization_only": map[string]any{"type": "boolean", "description": "Retain one bounded complete JSON file as a Visualization result reference instead of returning its rows"},
		"structured_only":    structuredOnlySchema,
	}, "required": []string{"path"}}
}
func (r *ReadFile) Call(ctx context.Context, s *session.Session, args map[string]any) (string, error) {
	detail, _ := ctx.Value(attachmentReadKey{}).(*CallDetail)
	cfg := r.limits(toolWindow(s))
	path, ok := args["path"].(string)
	if !ok || strings.TrimSpace(path) == "" {
		return "", failuref(FailureInvalidArgs, "path is required; use {\"path\":\"file.txt\"}")
	}
	refresh, _ := ctx.Value(compactionReadKey{}).(bool)
	if refresh {
		workspace, _ := s.WorkspaceLocation()
		_, _, zipped := splitZIPPath(path)
		if zipped || session.IsRetainedResultPath(path) || s.IsCaptureIndex(path) || s.IsSkillPath(path) ||
			args["visualization_only"] == true || args["structured_only"] == true {
			return "", failuref(FailureDenied, "this file requires an explicit read")
		}
		resolved, err := Resolve(workspace, s.ResolveOperatorPath(path))
		if err != nil {
			return "", declareCause(err, FailureInternal)
		}
		path = resolved
	}
	if session.IsRetainedResultPath(path) {
		detail := r.retained(ctx, s, path, args)
		return detail.Content, detail.Err
	}
	if err := validateReadSelection(args); err != nil {
		return "", declareCause(err, FailureInvalidArgs)
	}
	path = skills.ResolveIndexPath(s.SkillsRoot, path)
	archivePath, member, zipped := splitZIPPath(path)
	if !zipped {
		archivePath = path
	}
	resolved := s.PrivateToolResult(archivePath)
	var err error
	if resolved == "" {
		root, rootErr := s.ReadRoot(archivePath)
		if rootErr != nil {
			return "", declareCause(rootErr, FailureInternal)
		}
		resolved, err = resolveForSessionTool(ctx, s, root, archivePath)
		if err != nil {
			return "", declareCause(err, FailureInternal)
		}
	}
	if info, statErr := os.Stat(resolved); statErr == nil && info.IsDir() {
		return "path is a folder; use list_dir to inspect it.", nil
	}
	if args["visualization_only"] == true || args["structured_only"] == true {
		if zipped || len(args) != 2 {
			return "", failuref(FailureInvalidArgs, "a structured reference requires one JSON file without a window")
		}
		file, err := os.Open(resolved)
		if err != nil {
			return "", declareCause(err, FailureInternal)
		}
		defer file.Close()
		limit := min(cfg.MaxLimit, VisualizationSourceBytes)
		source, err := io.ReadAll(io.LimitReader(file, int64(limit)+1))
		if err != nil {
			return "", declareCause(err, FailureInternal)
		}
		verifyAttachmentRead(detail, s, resolved, zipped, source)
		result, valid := visualizationEnvelope(string(source), "")
		if len(source) > limit {
			return "", failuref(FailureTooLarge, "visualization source exceeds %d bytes; select a smaller JSON source", limit)
		}
		if !valid {
			return "", failuref(FailureInvalidArgs, "visualization source must be complete JSON within %d bytes", limit)
		}
		s.Touch(resolved)
		return "[visualization JSON]\n" + result, nil
	}
	var data []byte
	if zipped {
		files, listing, firstMember, zipErr := attachment.ReadZIP(resolved, r.zipLimit())
		if zipErr != nil {
			return "", declareCause(zipErr, FailureInvalidArgs)
		}
		if member == "" {
			s.Touch(resolved)
			if firstMember != "" {
				listing += "\n" + filepath.ToSlash(archivePath) + "/" + firstMember
			}
			return listing, nil
		}
		file, present := files[filepath.ToSlash(member)]
		if !present {
			return "", failuref(FailureNotFound, "zip member not found: %s; list the archive and use its member name", member)
		}
		if file.Refused != "" {
			return "", failuref(FailureDenied, "zip member refused: %s", member)
		}
		data = file.Data
	} else if refresh {
		data, err = readCompactionFile(resolved)
		if err != nil {
			return "", declareCause(err, FailureInternal)
		}
	} else {
		data, err = os.ReadFile(resolved)
		if err != nil {
			return "", declareCause(err, FailureInternal)
		}
	}
	verifyAttachmentRead(detail, s, resolved, zipped, data)
	if zipped && attachment.Classify(member) == attachment.Office {
		if data, err = attachment.ExtractOfficeBytes(member, data, r.zipLimit()); err != nil {
			return "", declareCause(err, FailureInvalidArgs)
		}
	}
	sample := data
	if len(sample) > 8192 {
		sample = sample[:8192]
	}
	// Item 384: a picture is not refused as binary. The result names it, and the run shows it to a
	// model that reads images, as an attached picture is shown, or says this model cannot see it.
	if !zipped && attachment.Classify(path) == attachment.Image && strings.HasPrefix(http.DetectContentType(sample), "image/") {
		s.Touch(resolved)
		return fmt.Sprintf("%s%s (%d bytes)", PicturePrefix, path, len(data)), nil
	}
	if bytes.IndexByte(sample, 0) >= 0 {
		return "", failuref(FailureInvalidArgs, "binary file refused: %s; select a UTF-8 text file", path)
	}
	if rawWindows, batch := args["windows"]; batch {
		result, succeeded := renderReadWindows(rawWindows.([]any), func(window map[string]any) (string, error) {
			text, err := readFileWindow(string(data), window, cfg)
			if err != nil {
				return "", declareCause(err, FailureInvalidArgs)
			}
			return text, nil
		})
		if succeeded {
			s.Touch(resolved)
		}
		return ContentDigestLine(data) + result, nil
	}
	result, err := readFileWindow(string(data), args, cfg)
	if err != nil {
		return "", declareCause(err, FailureInternal)
	}
	s.Touch(resolved)
	return ContentDigestLine(data) + result, nil
}

func readCompactionFile(path string) ([]byte, error) {
	const maxSource = 1 << 20
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxSource {
		return nil, failuref(FailureTooLarge, "file is unavailable for compaction refresh")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxSource+1))
	if len(data) > maxSource {
		return nil, failuref(FailureTooLarge, "file is unavailable for compaction refresh")
	}
	return data, err
}

func renderReadWindows(windows []any, read func(map[string]any) (string, error)) (string, bool) {
	results := make([]string, 0, len(windows))
	succeeded := false
	for index, rawWindow := range windows {
		windowArgs, ok := rawWindow.(map[string]any)
		label := fmt.Sprintf("window %d", index+1)
		if ok {
			if value, exists := windowArgs["label"].(string); exists && strings.TrimSpace(value) != "" {
				label = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(value, "\r", " "), "\n", " "))
				labelRunes := []rune(label)
				if len(labelRunes) > 80 {
					label = string(labelRunes[:80])
				}
			}
		}
		if !ok {
			results = append(results, fmt.Sprintf("[read_file %s error]\nwindow must be an object", label))
			continue
		}
		result, windowErr := read(windowArgs)
		if windowErr != nil {
			results = append(results, fmt.Sprintf("[read_file %s error]\n%s", label, windowErr))
			continue
		}
		succeeded = true
		results = append(results, fmt.Sprintf("[read_file %s]\n%s", label, result))
	}
	return strings.Join(results, "\n\n"), succeeded
}

// ContentDigestLine is WHAT THIS READ SAW, in a form an edit can
// carry back. The whole FILE's digest heads every read - not the window's, because
// what an edit needs to know is whether the file changed underneath it, and a
// window can be identical while the rest of the file is rewritten.
//
// Twelve hex characters is 48 bits. It is here to catch a file that changed between
// a read and an edit, which is an accident and not an attack, and it costs one short
// line of a read the model was going to spend hundreds of tokens on.
func ContentDigestLine(data []byte) string {
	return fmt.Sprintf("[file sha256=%s]\n", ContentDigest(data))
}

// ContentDigest is the short digest read_file reports and edit_file compares.
func ContentDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])[:12]
}

func readFileWindow(text string, args map[string]any, cfg config.ReadFileTool) (string, error) {
	if _, nested := args["windows"]; nested {
		return "", failuref(FailureInvalidArgs, "a window cannot contain windows; put each line or byte selector in the top-level windows array")
	}
	if err := validateReadSelection(args); err != nil {
		return "", declareCause(err, FailureInvalidArgs)
	}
	if lineMode(args) {
		result, lineErr := numberedReadFileLines(text, number(args["line"], 1), number(args["lines"], 200))
		if lineErr != nil {
			return "", lineErr
		}
		return result, nil
	}
	offset := number(args["offset"], 1)
	limit := number(args["limit"], cfg.DefaultLimit)
	limit = min(limit, cfg.MaxLimit)
	window, err := windowUTF8(text, offset, limit)
	if err != nil {
		return "", declareCause(err, FailureInvalidArgs)
	}
	return numberedReadFileWindow(text, window), nil
}

func validateReadSelection(args map[string]any) error {
	mixed := func(keys ...string) []string {
		var out []string
		for _, key := range keys {
			if _, ok := args[key]; ok {
				out = append(out, key)
			}
		}
		return out
	}
	if raw, batch := args["windows"]; batch {
		if fields := mixed("offset", "limit", "line", "lines"); len(fields) > 0 {
			return failuref(FailureInvalidArgs, "windows cannot be combined with top-level %s; keep path and windows, and remove those top-level fields", strings.Join(fields, ", "))
		}
		windows, ok := raw.([]any)
		if !ok || len(windows) < 1 || len(windows) > 32 {
			return failuref(FailureInvalidArgs, "windows must contain between 1 and 32 entries")
		}
		return nil
	}
	if lineMode(args) {
		if fields := mixed("offset", "limit"); len(fields) > 0 {
			return failuref(FailureInvalidArgs, "line mode cannot be combined with byte %s; keep line and optional lines", strings.Join(fields, ", "))
		}
	}
	return nil
}

// PicturePrefix opens read_file's result for a picture (item 384).
const PicturePrefix = "picture: "

// lineMode: line or lines selects lines; lines alone reads from line 1 (item 384).
func lineMode(args map[string]any) bool {
	_, line := args["line"]
	_, lines := args["lines"]
	return line || lines
}

func numberedReadFileLines(text string, line, count int) (string, error) {
	if line < 1 {
		return "", failuref(FailureInvalidArgs, "line must be at least 1")
	}
	if count < 1 || count > 2000 {
		return "", failuref(FailureInvalidArgs, "lines must be between 1 and 2000")
	}
	values := strings.Split(text, "\n")
	if strings.HasSuffix(text, "\n") {
		values = values[:len(values)-1]
	}
	total := len(values)
	start := line - 1
	if start > total {
		return "", failuref(FailureInvalidArgs, "line %d is past end of file (%d lines)", line, total)
	}
	end := min(total, start+count)
	return formatNumberedReadLines(values[start:end], line, total)
}

func formatNumberedReadLines(values []string, line, total int) (string, error) {
	if line-1 > total {
		return "", failuref(FailureInvalidArgs, "line %d is past end of file (%d lines)", line, total)
	}
	more := line-1+len(values) < total
	header := fmt.Sprintf("[line window: line=%d lines=%d total_lines=%d more=%t", line, len(values), total, more)
	if more {
		header += fmt.Sprintf(" next_line=%d", line+len(values))
	}
	header += "]"
	if len(values) == 0 {
		return header, nil
	}
	numbered := make([]string, 0, len(values))
	for index, value := range values {
		numbered = append(numbered, fmt.Sprintf("%d: %s", line+index, strings.TrimSuffix(value, "\r")))
	}
	return header + "\n" + strings.Join(numbered, "\n"), nil
}

func numberedReadFileWindow(text string, window byteWindow) string {
	data := []byte(text)
	start := window.Offset - 1
	end := start + window.Bytes
	startLine := 1 + bytes.Count(data[:start], []byte{'\n'})
	startMidLine := start > 0 && data[start-1] != '\n'
	endMidLine := end < len(data) && (end == 0 || data[end-1] != '\n')
	return formatNumberedByteWindow(window, startLine, startMidLine, endMidLine)
}

func formatNumberedByteWindow(window byteWindow, startLine int, startMidLine, endMidLine bool) string {
	header := byteWindowHeader(window)
	header = header[:len(header)-1] + fmt.Sprintf(" start_line=%d start_mid_line=%t end_mid_line=%t]", startLine, startMidLine, endMidLine)
	if window.Content == "" {
		return header
	}

	lines := strings.Split(window.Content, "\n")
	trailingNewline := strings.HasSuffix(window.Content, "\n")
	if trailingNewline {
		lines = lines[:len(lines)-1]
	}
	numbered := make([]string, 0, len(lines))
	for index, line := range lines {
		numbered = append(numbered, fmt.Sprintf("%d: %s", startLine+index, strings.TrimSuffix(line, "\r")))
	}
	body := strings.Join(numbered, "\n")
	if trailingNewline {
		body += "\n"
	}
	return header + "\n" + body
}
func (r *ReadFile) Configure(value config.Config) {
	r.mu.Lock()
	r.cfg = value.Tools.ReadFile
	r.maxZIP = value.Tools.Attachments.MaxBytes
	r.mu.Unlock()
}

func splitZIPPath(value string) (string, string, bool) {
	slash := strings.ReplaceAll(value, `\`, "/")
	end := strings.Index(strings.ToLower(slash), ".zip/")
	if end < 0 && strings.HasSuffix(strings.ToLower(slash), ".zip") {
		end = len(slash) - 4
	}
	if end < 0 {
		return "", "", false
	}
	end += 4
	return filepath.FromSlash(slash[:end]), strings.TrimPrefix(slash[end:], "/"), true
}
func (r *ReadFile) config() config.ReadFileTool { r.mu.RLock(); defer r.mu.RUnlock(); return r.cfg }
func (r *ReadFile) zipLimit() int64             { r.mu.RLock(); defer r.mu.RUnlock(); return r.maxZIP }
func number(value any, fallback int) int {
	if value == nil {
		return fallback
	}
	if n, ok := value.(float64); ok {
		return int(n)
	}
	if n, ok := value.(int); ok {
		return n
	}
	return fallback
}
