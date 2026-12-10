package memory

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestNamedRecordWholeSearchAndOwnership365(t *testing.T) {
	root := t.TempDir()
	m := testManager(t, root, root)
	body := strings.Repeat("π record data ", 500)
	if _, err := m.SaveRecord("writer", "Reference", body, "", true); err != nil {
		t.Fatal(err)
	}
	index, err := m.RecordIndex("writer", "")
	if err != nil || !strings.Contains(index, "Reference") || strings.Contains(index, "record data") {
		t.Fatal(index, err)
	}
	reopened := testManager(t, root, root)
	page, err := reopened.OpenRecord("writer", "", "Reference", 0)
	if err != nil || sha256.Sum256([]byte(page.Content)) != sha256.Sum256([]byte(body)) || !page.Untrusted {
		t.Fatal("open", err)
	}
	matches, total, err := reopened.SearchRecords("writer", "", "data", 0, 20)
	if err != nil || total != 1 || len(matches) != 1 || matches[0].Name != "Reference" {
		t.Fatal(matches, total, err)
	}
	if _, err := m.OpenRecord("other", "", "Reference", 0); err == nil {
		t.Fatal("other agent saw record")
	}
	if err := os.RemoveAll(filepath.Join(m.recordsDir("writer"), "index")); err != nil {
		t.Fatal(err)
	}
	if next, err := reopened.RecordIndex("writer", ""); err != nil || next != index {
		t.Fatal("index changed on reopen", err)
	}
}

func TestNamedRecordAppendReplaceAndUnicodePage365(t *testing.T) {
	root := t.TempDir()
	m := testManager(t, root, root)
	body := strings.Repeat("€", 15000)
	for _, op := range []struct{ operation, text, want string }{{"", body, "stored"}, {"append", "end", "appended"}} {
		what, err := m.SaveRecord("writer", "Long", op.text, op.operation, false)
		if what != op.want || err != nil {
			t.Fatal(what, err)
		}
	}
	var out strings.Builder
	var offset int64
	for {
		p, err := m.OpenRecord("writer", "", "Long", offset)
		if err != nil {
			t.Fatal(err)
		}
		out.WriteString(p.Content)
		if p.Next == nil {
			break
		}
		offset = *p.Next
	}
	if out.String() != body+"end" {
		t.Fatal("paged body differs")
	}
	if what, err := m.SaveRecord("writer", "Long", "new", "replace", false); err != nil || what != "replaced" {
		t.Fatal(what, err)
	}
	page, err := m.OpenRecord("writer", "", "Long", 0)
	if err != nil || page.Content != "new" {
		t.Fatal(page, err)
	}
}

func TestUpgradeNamedRecordsFiveNotes365(t *testing.T) {
	root := t.TempDir()
	m := testManager(t, root, root)
	if err := os.MkdirAll(m.Dir(), 0700); err != nil {
		t.Fatal(err)
	}
	long := "2026-01-03 2026-01-02 Example service " + strings.Repeat("material ", 35) + "end"
	other := "Second record " + strings.Repeat("other ", 50) + "end"
	path := m.SharedPath()
	short := "- First.\n- Second.\n- Third.\n"
	if err := os.WriteFile(path, []byte(short+"- 2026-02-01 "+long+"\n- "+other+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	moved, kept, ran, err := m.MigrateRecords()
	if err != nil || moved != 2 || kept != 3 || !ran {
		t.Fatal(moved, kept, ran, err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != short {
		t.Fatal("short notes changed", err)
	}
	notes, count, err := m.SearchRecords("reader", "", "Example service", 0, 10)
	if err != nil || count != 1 || !strings.HasPrefix(notes[0].Name, "Example service") {
		t.Fatal(notes, count, err)
	}
	for _, v := range []string{long, other} {
		page, err := m.OpenRecord("reader", "", storedNoteName("", v), 0)
		if err != nil || sha256.Sum256([]byte(page.Content)) != sha256.Sum256([]byte(v)) {
			t.Fatal("migrated record differs", err)
		}
	}
	if _, _, ran, err = m.MigrateRecords(); err != nil || ran {
		t.Fatal("repeated migration", err)
	}
	if _, err = os.Stat(filepath.Join(m.Dir(), ".named-records-v1")); err != nil {
		t.Fatal(err)
	}
}
func TestMemoryFourThousandTokenBound365(t *testing.T) {
	root := t.TempDir()
	m := testManager(t, root, root)
	path := m.SharedPath()
	start := time.Now()
	var moved int
	for i := 0; i < 105; i++ {
		text := fmt.Sprintf("Rule %03d %s.", i, strings.Repeat("a", 150+i%24))
		_, count, err := m.WriteNoteResult(path, Write{Note: text, Scope: "user", Budget: 4000})
		if err != nil {
			t.Fatal(err)
		}
		moved += count
	}
	lines, tokens, err := m.MemoryUsage("writer")
	if err != nil || tokens > 4000 || moved == 0 || lines+moved != 105 {
		t.Fatal(lines, tokens, moved, err)
	}
	_, count, err := m.SearchRecords("writer", "", "Rule", 0, 10)
	if err != nil || count != moved {
		t.Fatal(count, moved, err)
	}
	t.Logf("full memory: %d lines, %d/4000 tokens, %d intact records, %d ms", lines, tokens, moved, time.Since(start).Milliseconds())
}
func TestIndexChangesOnlyNamedRecord365(t *testing.T) {
	root := t.TempDir()
	store := testManager(t, root, root)
	for _, name := range []string{"One", "Two"} {
		if _, err := store.SaveRecord("writer", name, "body", "", false); err != nil {
			t.Fatal(err)
		}
	}
	before, err := store.RecordIndex("writer", "")
	if err != nil {
		t.Fatal(err)
	}
	steps := []struct{ op, text, want string }{{"append", " plus", "appended"}, {"replace", "next", "replaced"}}
	for _, step := range steps {
		if got, err := store.SaveRecord("writer", "One", step.text, step.op, false); err != nil || got != step.want {
			t.Fatal(got, err)
		}
		after, err := store.RecordIndex("writer", "")
		b, a := strings.Split(before, "\n"), strings.Split(after, "\n")
		if err != nil || len(a) != 3 || len(b) != 3 || b[0] != a[0] || b[1] == a[1] || b[2] != a[2] {
			t.Fatal("unrelated row changed or target stayed stale", err)
		}
		before = after
	}
}
func TestNewChatChoosesMigratedServiceRecord365(t *testing.T) {
	root := t.TempDir()
	store := testManager(t, root, root)
	body := "2026-01-02 2026-01-01 Example Service " + strings.Repeat("specification ", 24)
	if err := os.MkdirAll(store.Dir(), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store.SharedPath(), []byte("- 2026-02-01 "+body+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := store.MigrateRecords(); err != nil {
		t.Fatal(err)
	}
	hits := 0
	for _, query := range []string{"How does Example Service work?", "What was the Example Service decision?", "Read back the specification for Example Service.", "Look up Example Service.", "Which spec applies to Example Service?"} {
		reopened := testManager(t, root, root)
		index, err := reopened.RecordIndex("writer", "")
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(index, "\n") {
			quoted, _, found := strings.Cut(line, " — ")
			if !found {
				continue
			}
			name, err := strconv.Unquote(quoted)
			words := strings.Fields(name)
			if err != nil || len(words) < 2 || !strings.Contains(query, strings.Join(words[:2], " ")) {
				continue
			}
			page, err := reopened.OpenRecord("writer", "", name, 0)
			if err == nil && page.Content == body {
				hits++
				break
			}
		}
	}
	if hits < 4 {
		t.Fatalf("opened %d of 5", hits)
	}
}
