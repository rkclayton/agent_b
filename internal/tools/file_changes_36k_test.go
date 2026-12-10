package tools

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// source is n lines of source-like text, about 60 bytes a line.
func source36k(n int, word string) string {
	var b strings.Builder
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, "\tvalue%04d := compute(%q, %d) // line of ordinary source\n", i, word, i)
	}
	return b.String()
}

// Item 36k (g): a whole-file write of 24 KB keeps both counts and a diff cut at a line end.
func TestAWholeFileWriteOver8KBKeepsCountsAndACutDiff36k(t *testing.T) {
	before, after := source36k(410, "old"), source36k(410, "new")
	if len(after) < 24<<10 || len(after) > changeFileBytes {
		t.Fatalf("fixture is %d bytes", len(after))
	}
	change := recordedFileChange("main.go", writtenFileVersion([]byte(before)), writtenFileVersion([]byte(after)))
	if change.Status != "" || change.Added != 410 || change.Removed != 410 || !change.Cut {
		t.Fatalf("status=%q added=%d removed=%d cut=%t", change.Status, change.Added, change.Removed, change.Cut)
	}
	if len(change.Diff) > changeTextBytes || !strings.HasPrefix(change.Diff, "--- a/main.go\n+++ b/main.go\n@@ ") {
		t.Fatalf("diff %d bytes: %.60q", len(change.Diff), change.Diff)
	}
	for _, line := range strings.Split(change.Diff, "\n")[3:] {
		if !strings.HasSuffix(line, "// line of ordinary source") {
			t.Fatalf("the diff is not cut at a line end: %q", line)
		}
	}
}

// Item 36k (g): one call's changes no longer share one limit; each file has its own.
func TestTwoLargeWritesInOneCallEachKeepTheirDiff36k(t *testing.T) {
	record := &fileChanges{}
	for _, name := range []string{"one.go", "two.go"} {
		record.recordWrite(name, writtenFileVersion([]byte(source36k(400, "old"))), nil, false, writtenFileVersion([]byte(source36k(400, name))))
	}
	if len(record.items) != 2 {
		t.Fatalf("%d records", len(record.items))
	}
	for _, change := range record.items {
		if change.Status != "" || change.Diff == "" || !change.Cut || change.Added != 400 {
			t.Fatalf("%s: status=%q diff=%d cut=%t added=%d", change.Path, change.Status, len(change.Diff), change.Cut, change.Added)
		}
	}
}

// Item 36k (g): a new file says how many lines it has.
func TestANewFileCountsItsLines36k(t *testing.T) {
	change := recordedFileChange("new.go", fileVersion{}, writtenFileVersion([]byte(source36k(300, "x"))))
	if change.Added != 300 || change.Removed != 0 || !strings.HasPrefix(change.Diff, "--- /dev/null") {
		t.Fatalf("added=%d removed=%d %.40q", change.Added, change.Removed, change.Diff)
	}
	// a file over the file limit is still a notice, now with its size
	big := recordedFileChange("big.go", fileVersion{}, writtenFileVersion([]byte(strings.Repeat("x\n", changeFileBytes))))
	if big.Status != "" || big.Added != changeFileBytes || !big.Cut || big.Diff == "" {
		t.Fatalf("over the limit: %+v", big)
	}
}

// Item 36k W0: what a turn of twenty whole-file edits costs at the 8 KB limit and at 64 KB.
func TestMeasureATurnOfTwentyEdits36k(t *testing.T) {
	total := 0
	for i := 0; i < 20; i++ {
		change := recordedFileChange("main.go", writtenFileVersion([]byte(source36k(1000, fmt.Sprint(i)))), writtenFileVersion([]byte(source36k(1000, fmt.Sprint(i+1)))))
		data, _ := json.Marshal([]FileChange{change})
		total += len(data)
	}
	// at 64 KB a change keeps its whole diff: two sides of about 60 KB each, and more
	raw := len(source36k(1000, "x")) * 2
	t.Logf("twenty whole-file edits: %d bytes at the 8 KB limit; at 64 KB about %d (%d a change, before JSON escaping)", total, 20*min(raw, 64<<10), min(raw, 64<<10))
}
