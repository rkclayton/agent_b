package tools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"
)

const (
	changeFileBytes = 64 << 10
	changeTextBytes = 8 << 10
	changeFileCount = 8
)

type FileChange struct {
	Path   string `json:"path,omitempty"`
	Diff   string `json:"diff,omitempty"`
	Status string `json:"status,omitempty"`
	// item 36c: a partial_workspace record says how many files were compared of how many
	// the folder tracks; AtLeast when the folder's list was itself cut at its bound
	Watched int  `json:"watched,omitempty"`
	Of      int  `json:"of,omitempty"`
	AtLeast bool `json:"at_least,omitempty"`
}

type fileChangesKey struct{}

type fileChanges struct {
	items []FileChange
	bytes int
}

// WithFileChanges collects only receipts from the operation that actually ran.
// The recorder is local to a single dispatcher call, including its identity retry.
func WithFileChanges(ctx context.Context) (context.Context, func() []FileChange) {
	record := &fileChanges{}
	return context.WithValue(ctx, fileChangesKey{}, record), func() []FileChange { return record.items }
}

func changeRecorder(ctx context.Context) *fileChanges {
	record, _ := ctx.Value(fileChangesKey{}).(*fileChanges)
	return record
}

func (r *fileChanges) add(change FileChange) {
	if change.Diff == "" && change.Status == "" || len(r.items) > changeFileCount {
		return
	}
	if len(r.items) == changeFileCount {
		r.items = append(r.items, FileChange{Status: "more_files"})
		return
	}
	if len(change.Path) > 512 || strings.ContainsAny(change.Path, "\r\n") {
		change = FileChange{Status: "unavailable"}
	}
	if len(change.Diff) > changeTextBytes-r.bytes {
		change.Diff, change.Status = "", "size_limit"
	}
	r.bytes += len(change.Diff)
	r.items = append(r.items, change)
}

func (r *fileChanges) recordWrite(path string, before fileVersion, expected []byte, verifyBaseline bool, after fileVersion) {
	if verifyBaseline && before.status == "" && (!before.exists || !bytes.Equal(before.data, expected)) {
		before.status = "unavailable"
	}
	r.add(recordedFileChange(path, before, after))
}

type fileVersion struct {
	data   []byte
	exists bool
	status string
}

func captureFileVersion(path string) fileVersion {
	return captureVersion(path, os.Lstat, os.Open)
}

func captureVersion(path string, stat func(string) (os.FileInfo, error), open func(string) (*os.File, error)) fileVersion {
	info, err := stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return fileVersion{}
	}
	if err != nil || !info.Mode().IsRegular() {
		return fileVersion{status: "unavailable"}
	}
	if info.Size() > changeFileBytes {
		return fileVersion{status: "size_limit"}
	}
	file, err := open(path)
	if err != nil {
		return fileVersion{status: "unavailable"}
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) || !opened.Mode().IsRegular() {
		return fileVersion{status: "unavailable"}
	}
	data, readErr := io.ReadAll(io.LimitReader(file, changeFileBytes+1))
	after, statErr := stat(path)
	if readErr != nil || statErr != nil || !os.SameFile(info, after) ||
		info.Size() != int64(len(data)) || !info.ModTime().Equal(after.ModTime()) {
		return fileVersion{status: "unavailable"}
	}
	return fileVersion{data: data, exists: true}
}

func writtenFileVersion(data []byte) fileVersion {
	if len(data) > changeFileBytes {
		return fileVersion{status: "size_limit"}
	}
	return fileVersion{data: data, exists: true}
}

func recordedFileChange(path string, before, after fileVersion) FileChange {
	change := FileChange{Path: path, Status: before.status}
	if change.Status == "" {
		change.Status = after.status
	}
	if change.Status != "" || before.exists == after.exists && bytes.Equal(before.data, after.data) {
		return change
	}
	if !utf8.Valid(before.data) || !utf8.Valid(after.data) || bytes.IndexByte(before.data, 0) >= 0 || bytes.IndexByte(after.data, 0) >= 0 {
		change.Status = "binary"
		return change
	}
	change.Diff = capturedUnifiedDiff(path, before, after)
	if change.Diff == "" {
		change.Status = "size_limit"
	}
	return change
}

type diffLine struct {
	kind byte
	text string
}

func capturedUnifiedDiff(path string, before, after fileVersion) string {
	old := strings.SplitAfter(string(before.data), "\n")
	new := strings.SplitAfter(string(after.data), "\n")
	if old[len(old)-1] == "" {
		old = old[:len(old)-1]
	}
	if new[len(new)-1] == "" {
		new = new[:len(new)-1]
	}
	prefix := 0
	for prefix < len(old) && prefix < len(new) && old[prefix] == new[prefix] {
		prefix++
	}
	tail := 0
	for tail < len(old)-prefix && tail < len(new)-prefix && old[len(old)-1-tail] == new[len(new)-1-tail] {
		tail++
	}
	start := max(0, prefix-3)
	oldChanged := old[prefix : len(old)-tail]
	newChanged := new[prefix : len(new)-tail]
	// Bound the matrix and the number of lines even when one side is empty.
	if len(oldChanged)+len(newChanged) > 1000 {
		return ""
	}
	lines := make([]diffLine, 0, len(oldChanged)+len(newChanged)+6)
	for _, line := range old[start:prefix] {
		lines = append(lines, diffLine{' ', line})
	}
	lines = appendChangedLines(lines, oldChanged, newChanged)
	for _, line := range old[len(old)-tail : len(old)-tail+min(3, tail)] {
		lines = append(lines, diffLine{' ', line})
	}
	oldPath, newPath := "a/"+path, "b/"+path
	if !before.exists {
		oldPath = "/dev/null"
	}
	if !after.exists {
		newPath = "/dev/null"
	}
	var result strings.Builder
	fmt.Fprintf(&result, "--- %s\n+++ %s\n", oldPath, newPath)
	if !appendFileHunks(&result, lines, start) || result.Len() > changeTextBytes {
		return ""
	}
	return strings.TrimSuffix(result.String(), "\n")
}

func appendChangedLines(lines []diffLine, old, new []string) []diffLine {
	width := len(new) + 1
	common := make([]uint16, (len(old)+1)*width)
	for i := len(old) - 1; i >= 0; i-- {
		for j := len(new) - 1; j >= 0; j-- {
			at := i*width + j
			if old[i] == new[j] {
				common[at] = common[at+width+1] + 1
			} else {
				common[at] = max(common[at+width], common[at+1])
			}
		}
	}
	for i, j := 0, 0; i < len(old) || j < len(new); {
		switch {
		case i < len(old) && j < len(new) && old[i] == new[j]:
			lines = append(lines, diffLine{' ', old[i]})
			i++
			j++
		case i < len(old) && (j == len(new) || common[(i+1)*width+j] >= common[i*width+j+1]):
			lines = append(lines, diffLine{'-', old[i]})
			i++
		default:
			lines = append(lines, diffLine{'+', new[j]})
			j++
		}
	}
	return lines
}

func appendFileHunks(result *strings.Builder, lines []diffLine, offset int) bool {
	oldLine, newLine := offset, offset
	for len(lines) > 0 {
		first := 0
		for first < len(lines) && lines[first].kind == ' ' {
			first++
		}
		if first == len(lines) {
			break
		}
		skip := max(0, first-3)
		oldLine, newLine = oldLine+skip, newLine+skip
		lines, first = lines[skip:], first-skip
		last := first
		for next := first + 1; next < len(lines) && next-last <= 7; next++ {
			if lines[next].kind != ' ' {
				last = next
			}
		}
		end := min(last+4, len(lines))
		oldCount, newCount := 0, 0
		for _, line := range lines[:end] {
			if line.kind != '+' {
				oldCount++
			}
			if line.kind != '-' {
				newCount++
			}
		}
		fmt.Fprintf(result, "@@ -%d,%d +%d,%d @@\n", patchLine(oldLine, oldCount), oldCount, patchLine(newLine, newCount), newCount)
		for _, line := range lines[:end] {
			if result.Len()+len(line.text)+2 > changeTextBytes {
				return false
			}
			result.WriteByte(line.kind)
			result.WriteString(line.text)
			if !strings.HasSuffix(line.text, "\n") {
				result.WriteString("\n\\ No newline at end of file\n")
			}
		}
		oldLine, newLine = oldLine+oldCount, newLine+newCount
		lines = lines[end:]
	}
	return true
}

func patchLine(offset, count int) int {
	if count == 0 {
		return offset
	}
	return offset + 1
}
