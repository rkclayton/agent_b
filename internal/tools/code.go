package tools

import (
	"fmt"
	"math"
	"net/url"
	"path/filepath"
	"strings"

	"harness/internal/config"
)

type Code struct{ diagnostics *languageDiagnostics }
type codePosition struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}
type codeRange struct{ Start, End codePosition }
type codeLocation struct {
	URI   string
	Range codeRange
}
type codeSymbol struct {
	Name                  string
	Kind                  int
	Location              codeLocation
	Range, SelectionRange codeRange
	Children              []codeSymbol
}
type codeEntry struct {
	kind, name, path string
	line, column     int
}

func NewCode(diagnostics *languageDiagnostics) *Code { return &Code{diagnostics: diagnostics} }
func (c *Code) Configure(cfg config.Config) {
	posture := cfg.Shell.ServiceAccount
	scope := []string{fmt.Sprint(cfg.Shell.OperatorContext, posture.Enabled), posture.Domain, posture.Account}
	for _, folder := range cfg.Shell.TrustedFolders {
		scope = append(scope, folder.Path)
	}
	c.diagnostics.configure(cfg.Tools.Diagnostics, cfg.Tools.ListDir.Ignore, strings.Join(scope, "\x00"))
}
func (*Code) Name() string { return "code" }
func (*Code) Description() string {
	return "Navigate project symbols and references with the configured language server."
}
func (*Code) Schema() map[string]any {
	return map[string]any{"type": "object", "properties": map[string]any{
		"action": map[string]any{"description": "Find a definition or its references, outline declarations, or search symbols.", "type": "string", "enum": []string{"definition", "references", "outline", "symbols"}},
		"name":   map[string]any{"description": "Symbol name for a lookup without a position or for a symbol search.", "type": "string"},
		"path":   map[string]any{"description": "Source file for a position lookup, or file or folder to outline.", "type": "string"},
		"line":   map[string]any{"description": "One-based source line for a position lookup.", "type": "integer", "minimum": 1},
		"column": map[string]any{"description": "One-based source column for a position lookup.", "type": "integer", "minimum": 1},
	}, "required": []string{"action"}}
}
func narrowCodeEntries(entries []codeEntry, path string, line int, name string) []codeEntry {
	out := entries[:0]
	for _, entry := range entries {
		if !strings.EqualFold(entry.name, name) {
			continue
		}
		if path != "" && !strings.EqualFold(filepath.Clean(entry.path), filepath.Clean(path)) {
			continue
		}
		if line > 0 && entry.line != line {
			continue
		}
		out = append(out, entry)
	}
	return out
}
func boundedCode(root, heading string, entries []codeEntry) string {
	lines := []string{heading}
	omitted := max(0, len(entries)-50)
	for _, entry := range entries[:min(50, len(entries))] {
		path := entry.path
		if relative, err := filepath.Rel(root, path); err == nil {
			path = relative
		}
		line := ""
		if entry.kind != "" {
			line = entry.kind + " " + entry.name + " " + filepath.ToSlash(path) + fmt.Sprintf(":%d", entry.line)
		} else {
			line = filepath.ToSlash(path) + fmt.Sprintf(":%d", entry.line)
			if entry.name != "" {
				line += " " + entry.name
			}
		}
		candidate := strings.Join(append(lines, line), "\n") + fmt.Sprintf("\n%d more", len(entries))
		if estimateCodeTokens(candidate) > 2000 {
			omitted += min(50, len(entries)) - len(lines) + 1
			break
		}
		lines = append(lines, line)
	}
	if omitted > 0 {
		lines = append(lines, fmt.Sprintf("%d more", omitted))
	}
	return strings.Join(lines, "\n")
}
func estimateCodeTokens(text string) int { return int(math.Ceil(float64(len([]rune(text))) / 3.6)) }
func uriPath(value string) string {
	parsed, err := url.Parse(value)
	if err != nil || parsed.Scheme != "file" || parsed.Host != "" && parsed.Host != "localhost" {
		return ""
	}
	path := filepath.FromSlash(parsed.Path)
	if len(path) >= 3 && path[0] == filepath.Separator && path[2] == ':' {
		path = path[1:]
	}
	return filepath.Clean(path)
}
func codeKind(kind int) string {
	if value := map[int]string{2: "module", 5: "class", 6: "method", 12: "function", 13: "variable", 14: "constant", 23: "struct"}[kind]; value != "" {
		return value
	}
	return "symbol"
}
