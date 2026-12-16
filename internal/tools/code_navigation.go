package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"harness/internal/session"
)

func (c *Code) Call(ctx context.Context, s *session.Session, args map[string]any) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, c.diagnostics.cold+2*c.diagnostics.timeout)
	defer cancel()
	action, _ := args["action"].(string)
	name, _ := args["name"].(string)
	requested, _ := args["path"].(string)
	line, column := number(args["line"], 0), number(args["column"], 0)
	switch action {
	case "definition", "references":
		if _, given := args["column"]; given && (column < 1 || line < 1 || requested == "") {
			return "", fmt.Errorf("path, line and column are required for a location query")
		}
		if column == 0 && strings.TrimSpace(name) == "" {
			return "", fmt.Errorf("give a name or a path, line and column")
		}
	case "symbols":
		if strings.TrimSpace(name) == "" {
			return "", fmt.Errorf("name is required")
		}
	case "outline":
	default:
		return "", fmt.Errorf("action must be definition, references, outline, or symbols")
	}
	root, file, err := c.project(ctx, s, requested)
	if err != nil {
		return "", err
	}
	if action == "outline" {
		return c.outline(ctx, root, file)
	}
	if info, err := os.Stat(file); err == nil && info.IsDir() {
		if column > 0 {
			return "", fmt.Errorf("a location query needs a source file")
		}
		paths, _ := c.sourceFiles(ctx, file, 1)
		if len(paths) == 0 {
			return "code: no configured source files found in the bounded folder scan. Use search.", nil
		}
		file = paths[0]
	}
	if action == "symbols" {
		entries, result := c.workspaceSymbols(ctx, root, file, name)
		if result.status != lspQueryOK {
			return codeFailure(root, file, "workspace symbols", result), nil
		}
		return codeHeading(root, "symbols:", entries, result), nil
	}
	if column > 0 {
		return c.navigate(ctx, root, file, action, &codePosition{Line: line, Character: column}, codePosition{})
	}
	entries, result := c.workspaceSymbols(ctx, root, file, name)
	if result.status == lspQueryUnsupported || result.status == lspQueryOK && len(entries) == 0 {
		// Servers may omit workspace symbols. A named declaration can still be
		// located through bounded per-document outlines.
		entries, result = c.outlineEntries(ctx, root, file, requested == "")
		if result.status == lspQueryOK && len(entries) > 0 {
			result.fallback = true
		}
	}
	if result.status != lspQueryOK {
		return codeFailure(root, file, "name lookup", result), nil
	}
	exactPath := ""
	if requested != "" {
		exactPath = file
	}
	entries = narrowCodeEntries(entries, exactPath, line, name)
	if len(entries) != 1 {
		return codeHeading(root, "candidates:", entries, result), nil
	}
	selected := entries[0]
	return c.navigate(ctx, root, selected.path, action, nil, codePosition{Line: selected.line - 1, Character: selected.column})
}

func (c *Code) navigate(ctx context.Context, root, file, action string, user *codePosition, serverPosition codePosition) (string, error) {
	params := map[string]any{"textDocument": map[string]string{"uri": fileURI(file)}, "position": serverPosition}
	if action == "references" {
		params["context"] = map[string]bool{"includeDeclaration": true}
	}
	result := c.diagnostics.query(ctx, root, file, "textDocument/"+action, params, user)
	if result.status != lspQueryOK {
		return codeFailure(root, file, action, result), nil
	}
	locations, err := decodeCodeLocations(result.data)
	if err != nil {
		return "code: language server returned invalid locations", nil
	}
	entries, partial := codeLocations(root, locations)
	result.partial = result.partial || partial
	return codeHeading(root, action+":", entries, result), nil
}

type linkLocation struct {
	codeLocation
	TargetURI            string
	TargetSelectionRange *codeRange
	TargetRange          *codeRange
}

func decodeCodeLocations(raw json.RawMessage) ([]codeLocation, error) {
	var links []linkLocation
	switch {
	case string(raw) == "null":
		return nil, nil
	case len(raw) > 0 && raw[0] == '{':
		var one linkLocation
		if err := json.Unmarshal(raw, &one); err != nil {
			return nil, err
		}
		links = []linkLocation{one}
	case len(raw) > 0 && raw[0] == '[':
		if err := json.Unmarshal(raw, &links); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("invalid location shape")
	}
	result := make([]codeLocation, 0, min(128, len(links)))
	for _, link := range links[:min(128, len(links))] {
		location := link.codeLocation
		if link.TargetURI != "" {
			location.URI = link.TargetURI
			if link.TargetSelectionRange != nil {
				location.Range = *link.TargetSelectionRange
			} else if link.TargetRange != nil {
				location.Range = *link.TargetRange
			} else {
				return nil, fmt.Errorf("missing target range")
			}
		}
		if location.URI == "" || location.Range.Start.Line < 0 || location.Range.Start.Character < 0 {
			return nil, fmt.Errorf("invalid location")
		}
		result = append(result, location)
	}
	return result, nil
}

func codeResultPath(root, uri string) string {
	path := uriPath(uri)
	if path == "" || !filepath.IsAbs(path) || !within(root, path) {
		return ""
	}
	real, err := session.RealPath(path)
	if err != nil || !within(root, real) || protectedCredentialPath(real) {
		return ""
	}
	return real
}

func codeLocations(root string, locations []codeLocation) ([]codeEntry, bool) {
	var output []codeEntry
	files := map[string]string{}
	skipped := false
	for _, location := range locations {
		path := codeResultPath(root, location.URI)
		if path == "" {
			skipped = true
			continue
		}
		line := location.Range.Start.Line + 1
		source, seen := files[path]
		if !seen && len(files) < 16 {
			source, _ = readLSPDocument(root, path)
			files[path] = source
		}
		text, _ := lineText(source, line)
		output = append(output, codeEntry{path: path, line: line, column: location.Range.Start.Character, name: strings.TrimSpace(text)})
	}
	return output, skipped || len(locations) >= 128
}

func lineText(source string, target int) (string, bool) {
	for line := 1; line < target; line++ {
		_, rest, ok := strings.Cut(source, "\n")
		if !ok {
			return "", false
		}
		source = rest
	}
	row, _, _ := strings.Cut(source, "\n")
	return row, true
}

func (c *Code) workspaceSymbols(ctx context.Context, root, file, name string) ([]codeEntry, lspResult) {
	result := c.diagnostics.query(ctx, root, file, "workspace/symbol", map[string]any{"query": name}, nil)
	if result.status != lspQueryOK {
		return nil, result
	}
	var symbols []codeSymbol
	if json.Unmarshal(result.data, &symbols) != nil {
		result.status = lspQueryFailed
		return nil, result
	}
	entries := make([]codeEntry, 0, min(128, len(symbols)))
	result.partial = len(symbols) > 128
	for _, symbol := range symbols[:min(128, len(symbols))] {
		path := codeResultPath(root, symbol.Location.URI)
		if path == "" {
			result.partial = true
			continue
		}
		pos := symbol.Location.Range.Start
		entries = append(entries, codeEntry{kind: codeKind(symbol.Kind), name: symbol.Name, path: path, line: pos.Line + 1, column: pos.Character})
	}
	return entries, result
}

func (c *Code) outline(ctx context.Context, root, file string) (string, error) {
	entries, result := c.outlineEntries(ctx, root, file, false)
	if result.status != lspQueryOK {
		return codeFailure(root, file, "outline", result), nil
	}
	return codeHeading(root, "outline:", entries, result), nil
}

func (c *Code) outlineEntries(ctx context.Context, root, file string, wholeProject bool) ([]codeEntry, lspResult) {
	files := []string{file}
	var result lspResult
	if info, err := os.Stat(file); wholeProject || err == nil && info.IsDir() {
		dir := file
		if wholeProject {
			dir = root
		}
		files, result.partial = c.sourceFiles(ctx, dir, codeOutlineFiles)
	}
	var entries []codeEntry
	for _, file := range files {
		if ctx.Err() != nil {
			result.partial = true
			break
		}
		reply := c.diagnostics.query(ctx, root, file, "textDocument/documentSymbol", map[string]any{"textDocument": map[string]string{"uri": fileURI(file)}}, nil)
		if reply.status != lspQueryOK {
			if len(files) == 1 {
				return nil, reply
			}
			result.partial = true
			if result.label == "" {
				result.label = reply.label
				result.status = reply.status
			}
			continue
		}
		if result.label == "" || result.status != lspQueryOK {
			result.label = reply.label
		}
		result.status = lspQueryOK
		result.indexing = result.indexing || reply.indexing
		var symbols []codeSymbol
		if json.Unmarshal(reply.data, &symbols) != nil {
			if len(files) == 1 {
				result.status = lspQueryFailed
				return nil, result
			}
			result.partial = true
			continue
		}
		entries = appendCodeSymbols(entries, symbols, root, file, 0)
		if len(entries) >= 128 {
			result.partial = true
			break
		}
	}
	return entries, result
}

func appendCodeSymbols(entries []codeEntry, symbols []codeSymbol, root, file string, depth int) []codeEntry {
	if depth > 12 {
		return entries
	}
	for _, symbol := range symbols {
		if len(entries) >= 128 {
			break
		}
		location, pos := file, symbol.Range.Start
		if symbol.SelectionRange != (codeRange{}) {
			pos = symbol.SelectionRange.Start
		}
		if symbol.Location.URI != "" {
			location, pos = codeResultPath(root, symbol.Location.URI), symbol.Location.Range.Start
		}
		if location == "" {
			continue
		}
		entries = append(entries, codeEntry{path: location, line: pos.Line + 1, column: pos.Character, kind: codeKind(symbol.Kind), name: symbol.Name})
		entries = appendCodeSymbols(entries, symbol.Children, root, file, depth+1)
	}
	return entries
}

func codeHeading(root, heading string, entries []codeEntry, result lspResult) string {
	if result.label != "" {
		heading += "\nServer " + result.label + " · project " + root
	}
	base := boundedCode(root, heading, entries)
	if len(entries) == 0 {
		if result.indexing {
			base += "\nIndexing · recheck shortly"
		} else {
			base += "\nNo matches"
		}
	}
	if result.fallback {
		base += "\nFound through bounded document outlines"
	}
	if result.partial {
		base += "\nPartial results · some locations were outside the project or exceeded the scan limit"
	}
	return base
}

func codeFailure(root, file, method string, result lspResult) string {
	switch result.status {
	case lspQueryMissing:
		extension := strings.ToLower(filepath.Ext(file))
		if extension == "" {
			extension = "this file type"
		}
		message := "code: no language server installed for " + extension + ". Use search."
		if _, available := codeServerRecipes[codeLanguage(extension)]; available {
			return message + " In Settings, open the agent's Skills & Tools, expand code, and select Install."
		}
		return message + " No language server install recipe is available for this file type."
	case lspQueryTimeout:
		if result.indexing {
			return "code: language server is indexing; recheck shortly"
		}
		return "code: language server did not answer in 3 s"
	case lspQueryUnsupported:
		return "code: " + method + " is unsupported by " + result.label + " · project " + root
	case lspQueryStartup:
		return "code: " + result.label + " did not initialize · project " + root
	case lspQueryBusy:
		return "code: language server is busy; retry shortly"
	case lspQueryCanceled:
		return "code: lookup canceled"
	case lspQueryBadPosition:
		return "code: line or column is outside the source file"
	default:
		return "code: " + method + " failed on " + result.label + " · project " + root
	}
}
