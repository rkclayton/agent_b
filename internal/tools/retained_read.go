package tools

import (
	"context"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"harness/internal/config"
	"harness/internal/session"
)

type ResultRange struct {
	Start int `json:"start"`
	End   int `json:"end"` // exclusive, one-based
}

type ResultReceipt struct {
	ID        string        `json:"id"`
	Label     string        `json:"label,omitempty"`
	Unit      string        `json:"unit"`
	Requested ResultRange   `json:"requested"`
	Delivered []ResultRange `json:"delivered"`
	Allowance int           `json:"allowance"`
	Next      int           `json:"next,omitempty"`
	End       bool          `json:"end,omitempty"`
	Limit     string        `json:"limit,omitempty"`
}

type retainedWindow struct {
	receipt ResultReceipt
	body    string
	total   int
}

// RetainedRead is transient. Only its receipts, without the copied content, are
// journaled as metadata. Rendering can shrink the windows after token accounting.
type RetainedRead struct{ windows []retainedWindow }

const RetainedReadMetadata = "_retained_read"

func (r *ReadFile) CallDetailed(ctx context.Context, s *session.Session, args map[string]any) CallDetail {
	path, _ := args["path"].(string)
	if session.IsRetainedResultPath(path) {
		return r.retained(ctx, s, path, args)
	}
	var detail CallDetail
	content, err := r.Call(context.WithValue(ctx, attachmentReadKey{}, &detail), s, args)
	if err == nil {
		var capture bool
		content, capture = captureReadContent(s, path, content)
		detail.Untrusted = detail.Untrusted || capture
	}
	return CallDetail{Content: content, Err: err, Untrusted: detail.Untrusted, Metadata: detail.Metadata}
}

func (r *ReadFile) retained(ctx context.Context, s *session.Session, id string, args map[string]any) CallDetail {
	if err := validateReadSelection(args); err != nil {
		return CallDetail{Err: declareCause(err, FailureInvalidArgs)}
	}
	if args["visualization_only"] == true || args["structured_only"] == true {
		return CallDetail{Err: failuref(FailureInvalidArgs, "read the saved result by window")}
	}
	if err := ctx.Err(); err != nil {
		return CallDetail{Err: declareCause(err, FailureInternal)}
	}
	data, err := s.ReadRetainedResult(id)
	if err != nil {
		return CallDetail{Err: declareCause(err, FailureInternal), Metadata: map[string]any{"retained_result_status": "unavailable"}}
	}
	text := string(data)
	if !utf8.ValidString(text) {
		return CallDetail{Err: failuref(FailureInvalidArgs, "saved tool result is not UTF-8")}
	}
	page := &RetainedRead{}
	windows := []any{args}
	if raw, found := args["windows"]; found {
		windows = raw.([]any)
	}
	cfg := r.limits(toolWindow(s))
	remaining := cfg.MaxLimit
	for index, raw := range windows {
		windowArgs, ok := raw.(map[string]any)
		if !ok {
			return CallDetail{Err: failuref(FailureInvalidArgs, "window %d must be an object", index+1)}
		}
		allowance := max(0, remaining/(len(windows)-index))
		window, err := retainedWindowFor(id, text, windowArgs, cfg, allowance)
		if err != nil {
			return CallDetail{Err: failuref(FailureInvalidArgs, "window %d: %w", index+1, err)}
		}
		remaining -= len(window.body)
		page.windows = append(page.windows, window)
	}
	content, receipts, _ := page.Fit(-1, nil)
	return CallDetail{Content: content, Untrusted: true, Metadata: map[string]any{RetainedReadMetadata: page, "read_receipts": receipts}}
}

func retainedWindowFor(id, text string, args map[string]any, cfg config.ReadFileTool, bytesLeft int) (retainedWindow, error) {
	if _, nested := args["windows"]; nested {
		return retainedWindow{}, failuref(FailureInvalidArgs, "a window cannot contain windows; put each selector in the top-level windows array")
	}
	if err := validateReadSelection(args); err != nil {
		return retainedWindow{}, err
	}
	label, _ := args["label"].(string)
	if len(label) > 80 {
		label = strings.ToValidUTF8(label[:80], "")
	}
	w := retainedWindow{receipt: ResultReceipt{ID: id, Label: label, Unit: "bytes"}, total: len(text)}
	offset, wanted := number(args["offset"], 1), number(args["limit"], cfg.DefaultLimit)
	if _, lineMode := args["line"]; lineMode {
		if args["offset"] != nil || args["limit"] != nil {
			return w, failuref(FailureInvalidArgs, "line and byte windows cannot be combined")
		}
		offset, wanted = number(args["line"], 1), number(args["lines"], 200)
		if offset < 1 || wanted < 1 || wanted > 2000 {
			return w, failuref(FailureInvalidArgs, "invalid line window; use line >= 1 and between 1 and 2000 lines")
		}
		w.receipt.Unit, w.receipt.Allowance = "lines", wanted
		var start int
		line := 1
		for start < len(text) && line < offset {
			next := strings.IndexByte(text[start:], '\n')
			if next < 0 {
				start = len(text)
			} else {
				start += next + 1
			}
			line++
		}
		w.total = strings.Count(text, "\n")
		if len(text) > 0 && text[len(text)-1] != '\n' {
			w.total++
		}
		if offset > w.total+1 {
			return w, failuref(FailureInvalidArgs, "line is past the saved result; use a line from the receipt")
		}
		end := start
		for units := 0; units < wanted && end < len(text); units++ {
			next := strings.IndexByte(text[end:], '\n')
			width := len(text) - end
			if next >= 0 {
				width = next + 1
			}
			if end+width-start > bytesLeft {
				w.receipt.Limit = "byte_allowance"
				break
			}
			end += width
		}
		w.body = text[start:end]
	} else {
		if args["lines"] != nil || offset < 1 || wanted < 1 || offset > len(text)+1 {
			return w, failuref(FailureInvalidArgs, "invalid byte window; use positive byte offsets and limits")
		}
		w.receipt.Allowance = min(wanted, cfg.MaxLimit, bytesLeft)
		if w.receipt.Allowance < wanted {
			w.receipt.Limit = "byte_allowance"
		}
		if w.receipt.Allowance > 0 {
			window, err := windowValidUTF8(text, offset, w.receipt.Allowance)
			if err != nil {
				return w, declareCause(err, FailureInvalidArgs)
			}
			w.body = window.Content
			if len(w.body) < w.receipt.Allowance && window.More {
				w.receipt.Limit = "utf8_boundary"
			}
		}
	}
	w.receipt.Requested = ResultRange{Start: offset, End: offset + min(wanted, int(^uint(0)>>1)-offset)}
	return w, nil
}

func (w retainedWindow) render(keep int) (string, ResultReceipt) {
	result := w.receipt
	body := w.body[:min(keep, len(w.body))]
	var units int
	if result.Unit == "lines" {
		if len(body) < len(w.body) {
			body = body[:strings.LastIndexByte(body, '\n')+1]
		}
		units = strings.Count(body, "\n")
		if len(body) > 0 && body[len(body)-1] != '\n' {
			units++
		}
	} else {
		for len(body) < len(w.body) && len(body) > 0 && !utf8.RuneStart(w.body[len(body)]) {
			body = body[:len(body)-1]
		}
		units = len(body)
	}
	if len(body) < len(w.body) {
		result.Limit = "context"
		result.Allowance = min(result.Allowance, units)
	} else if result.Unit == "lines" && result.Limit == "byte_allowance" {
		result.Allowance = units
	}
	start, end := result.Requested.Start, result.Requested.Start+units
	result.Delivered = []ResultRange{}
	if units > 0 {
		result.Delivered = append(result.Delivered, ResultRange{Start: start, End: end})
	}
	result.End = end == w.total+1
	if !result.End {
		result.Next = end
	}
	return body, result
}

func (p *RetainedRead) Fit(limit int, count func(string) int) (string, []ResultReceipt, int) {
	render := func(allowance int) (string, []ResultReceipt) {
		var text strings.Builder
		receipts := make([]ResultReceipt, 0, len(p.windows))
		for _, w := range p.windows {
			body, receipt := w.render(allowance)
			header, _ := json.Marshal(receipt)
			text.WriteString("[read_receipt ")
			text.Write(header)
			text.WriteString("]\n")
			text.WriteString(body)
			text.WriteByte('\n')
			receipts = append(receipts, receipt)
		}
		return text.String(), receipts
	}
	maximum := 0
	for _, w := range p.windows {
		maximum = max(maximum, len(w.body))
	}
	content, receipts := render(maximum)
	if count == nil {
		return content, receipts, 0
	}
	if tokens := count(content); limit < 0 || tokens <= limit {
		return content, receipts, tokens
	}
	content, receipts = render(0)
	tokens := count(content)
	for low, high := 1, maximum; low <= high; {
		mid := low + (high-low)/2
		text, next := render(mid)
		if used := count(text); used <= limit {
			content, receipts, tokens, low = text, next, used, mid+1
		} else {
			high = mid - 1
		}
	}
	if tokens > limit {
		return "", receipts, 0
	}
	return content, receipts, tokens
}
