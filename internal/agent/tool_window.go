package agent

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/session"
	"harness/internal/tools"
)

const (
	savedToolResultDir          = session.SavedToolResultDir
	savedToolResultSegmentBytes = session.RetainedResultBytes
)

// Leave room for the assistant tool-call message and request framing that are
// not part of the pre-turn budget. An oversized byte window is retried rather
// than appended and allowed to make the next model turn impossible.
const toolResultContextMargin = 1024

func resultAllowance(budget events.Budget, remaining int) int {
	if budget.NCtx <= 0 || budget.NCtx > 32768 || budget.Ceiling <= 0 {
		return remaining
	}
	limit := max(0, budget.Ceiling-fixedContextTokens(budget)) / 2
	if remaining < 0 {
		return limit
	}
	return min(remaining, limit)
}

func (r *Runner) fitWindowResult(
	ctx context.Context,
	s *session.Session,
	connection *config.Connection,
	name string,
	args map[string]any,
	content string,
	ok bool,
	metadata map[string]any,
	resultTokens int,
	availableTokens int,
	operatorContext bool,
) (string, bool, map[string]any, int) {
	count := func(value string) int { return r.textTokens(ctx, connection, value) }
	priority := ""
	if name == "web_search" {
		priority = tools.WebSearchStatus(metadata)
		if priority != "" {
			if strings.HasPrefix(content, "error: ") {
				priority = "error: " + priority
				content = strings.TrimPrefix(content, "error: ")
			}
			content = priority + "\n" + content
			resultTokens = count(content)
		}
	}
	if name == "search" {
		if heading, _ := metadata["search_heading"].(string); heading != "" {
			first, _, _ := strings.Cut(content, "\n")
			if strings.TrimPrefix(first, "error: ") == heading {
				priority = first
			}
		}
	}
	if page, retained := metadata[tools.RetainedReadMetadata].(*tools.RetainedRead); retained {
		content, receipts, tokens := page.Fit(availableTokens, count)
		bounded := cloneMetadata(metadata)
		delete(bounded, tools.RetainedReadMetadata)
		bounded["read_receipts"] = receipts
		return content, ok, bounded, tokens
	}
	if availableTokens < 0 || resultTokens <= availableTokens {
		return content, ok, metadata, resultTokens
	}
	path, offset, saveErr := r.saveToolResult(s, content)
	id := ""
	note := ""
	if saveErr == nil {
		id = s.RetainedResultID(path, offset, content)
	}
	if saveErr != nil {
		note = fmt.Sprintf("[tool result cut: %d bytes; saving the full output failed: %v]", len(content), saveErr)
	}
	cut, ranges := cutResultToTokens(content, note, id, availableTokens, count, priority)
	bounded := cloneMetadata(metadata)
	bounded["result_too_large"] = true
	bounded["original_result_tokens"] = resultTokens
	bounded["result_token_limit"] = availableTokens
	if saveErr == nil {
		bounded["saved_path"], bounded["saved_offset"], bounded["saved_bytes"] = id, 1, len(content)
		bounded["saved_storage_path"], bounded["saved_storage_offset"] = path, offset
		first := 1
		if len(ranges) > 0 && ranges[0].Start == 1 {
			first = ranges[0].End
		}
		bounded["read_receipts"] = []tools.ResultReceipt{{ID: id, Unit: "bytes", Requested: tools.ResultRange{Start: 1, End: len(content) + 1}, Delivered: ranges, Next: first, Limit: "context"}}
		if (name == "call_service" || name == "read_file" || name == "fetch_url") && ok && len(content) <= tools.RetainedSourceLimit(name) && bounded["visualization_source_sha256"] == nil {
			bounded["visualization_source_sha256"] = fmt.Sprintf("%x", sha256.Sum256([]byte(content)))
		}
	}
	return cut, ok, bounded, count(cut)
}

func (r *Runner) retainVisualizationInput(s *session.Session, item *runToolResult) {
	compact := compactStructuredResult(item)
	if (item.args["visualization_only"] != true && !compact) || !item.ok {
		return
	}
	raw, ok := tools.VisualizationResult(item.call.Name, item.content)
	if !ok || len(item.call.ID) > 160 {
		item.content, item.ok = "The tool did not return a complete Visualization source.", false
		if compact {
			item.content = "The tool did not return a usable structured JSON source."
		}
		return
	}
	derived := item.metadata[tools.StructuredCompactMetadata] == true
	var preview string
	if compact && !derived {
		var err error
		preview, err = tools.StructuredSourcePreview(raw, item.call.ID, item.call.Name == "fetch_url")
		if err != nil {
			item.content, item.ok = err.Error(), false
			return
		}
	} else if !compact {
		preview = fmt.Sprintf("Visualization result_id: %s\nThe tool retained %d bytes of JSON in this chat. %s", item.call.ID, len(raw), tools.VisualizationSourceShape(raw))
	}
	if compact && s.ReadGrant != "" && len(raw) > tools.HelperResultBytes {
		item.content, item.ok = "The structured result exceeds the helper's retained byte limit; select a smaller source.", false
		return
	}
	path, offset, err := r.saveToolResult(s, item.content)
	if err != nil {
		item.content, item.ok = "The chat could not retain the structured result.", false
		return
	}
	if derived {
		recordID := s.RetainedResultID(path, offset, item.content)
		preview, err = tools.StructuredResultPreview(raw, item.call.ID, recordID)
		if err != nil {
			item.content, item.ok = err.Error(), false
			return
		}
	}
	if compact && s.ReadGrant != "" {
		r.keepHelperResultContent(s.ID, item.call.ID, raw)
	}
	item.metadata = cloneMetadata(item.metadata)
	delete(item.metadata, tools.StructuredCompactMetadata)
	item.metadata["visualization_saved_path"] = path
	item.metadata["visualization_saved_offset"] = offset
	item.metadata["visualization_saved_bytes"] = len(item.content)
	item.metadata["visualization_source_sha256"] = fmt.Sprintf("%x", sha256.Sum256([]byte(item.content)))
	item.content = preview
}

func compactStructuredResult(item *runToolResult) bool {
	return item.metadata[tools.StructuredCompactMetadata] == true || item.args["structured_only"] == true &&
		(item.call.Name == "read_file" || item.call.Name == "fetch_url" || item.call.Name == "call_service")
}

func (r *Runner) saveToolResult(s *session.Session, content string) (string, int, error) {
	if s == nil || s.Workspace == "" {
		return "", 0, fmt.Errorf("chat scratch is unavailable")
	}
	if path, managed, err := s.SaveRetainedResult(content); managed {
		return path, 1, err
	}
	if len(content) > savedToolResultSegmentBytes {
		return "", 0, fmt.Errorf("tool result exceeds the retained byte limit")
	}
	dir := s.ToolResultDirectory()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", 0, err
	}
	paths := []string{filepath.Join(dir, "results-1.txt"), filepath.Join(dir, "results-2.txt")}
	active := 0
	left, leftErr := os.Stat(paths[0])
	right, rightErr := os.Stat(paths[1])
	if rightErr == nil && (leftErr != nil || right.ModTime().After(left.ModTime())) {
		active = 1
	}
	size := int64(0)
	if info, err := os.Stat(paths[active]); err == nil {
		size = info.Size()
	}
	flags := os.O_CREATE | os.O_APPEND | os.O_WRONLY
	if size > 0 && size+int64(len(content)) > savedToolResultSegmentBytes {
		active, size, flags = 1-active, 0, os.O_CREATE|os.O_TRUNC|os.O_WRONLY
	}
	file, err := os.OpenFile(paths[active], flags, 0o600)
	if err != nil {
		return "", 0, err
	}
	_, writeErr := file.WriteString(content)
	closeErr := file.Close()
	if writeErr != nil {
		return "", 0, writeErr
	}
	if closeErr != nil {
		return "", 0, closeErr
	}
	return savedToolResultDir + "/" + filepath.Base(paths[active]), int(size) + 1, nil
}

func savedToolResultRead(args map[string]any) bool {
	path, _ := args["path"].(string)
	path = strings.ToLower(filepath.ToSlash(filepath.Clean(filepath.FromSlash(path))))
	return path == savedToolResultDir || strings.HasPrefix(path, savedToolResultDir+"/")
}

func cutResultToTokens(content, note, id string, limit int, count func(string) int, priority string) (string, []tools.ResultRange) {
	valid := utf8.ValidString(content)
	build := func(keep int) (string, []tools.ResultRange) {
		headBytes := max(keep*2/3, len(priority))
		head := strings.ToValidUTF8(content[:headBytes], "")
		tail := strings.ToValidUTF8(content[len(content)-max(0, keep-headBytes):], "")
		ranges := []tools.ResultRange{}
		if valid && len(head) > 0 {
			ranges = append(ranges, tools.ResultRange{Start: 1, End: len(head) + 1})
		}
		if valid && len(tail) > 0 {
			ranges = append(ranges, tools.ResultRange{Start: len(content) - len(tail) + 1, End: len(content) + 1})
		}
		message := note
		if id != "" {
			offset := 1
			if valid {
				offset = len(head) + 1
			}
			message = fmt.Sprintf("[tool result cut: %d of %d bytes returned; limit %d tokens; full output saved; use read_file path=%s offset=%d]", len(head)+len(tail), len(content), limit, id, offset)
		}
		return head + "\n\n" + message + "\n\n" + tail, ranges
	}
	low, high, best := 0, len(content), ""
	var ranges []tools.ResultRange
	for low <= high {
		keep := low + (high-low)/2
		candidate, delivered := build(keep)
		if count(candidate) <= limit {
			best, ranges, low = candidate, delivered, keep+1
		} else {
			high = keep - 1
		}
	}
	if best == "" && priority != "" && count(priority) <= limit {
		return priority, []tools.ResultRange{{Start: 1, End: len(priority) + 1}}
	}
	return best, ranges
}

func cloneMetadata(source map[string]any) map[string]any {
	clone := make(map[string]any, len(source)+5)
	for key, value := range source {
		clone[key] = value
	}
	return clone
}
