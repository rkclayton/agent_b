package events

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"
	"time"
)

func testWriters(t *testing.T, dir string) *Writers {
	t.Helper()
	writers, err := NewWriters(dir)
	if err != nil {
		t.Fatal(err)
	}
	return writers
}

func testSession(t *testing.T, writers *Writers, id string) string {
	t.Helper()
	path, err := writers.OpenSession(id)
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func TestChatHistoryStreamsOneHundredMegabytes2qh(t *testing.T) {
	writers := testWriters(t, t.TempDir())
	t.Cleanup(func() { _ = writers.Close() })
	if err := writers.Write(New(SessionCreated, "large-chat", "", map[string]any{})); err != nil {
		t.Fatal(err)
	}
	body := strings.Repeat("x", 64*1024)
	for index := 0; index < 1600; index++ {
		content := body
		if index == 1599 {
			content += " LAST-100MB-NEEDLE"
		}
		if err := writers.Write(New(MessageAppended, "large-chat", "run", map[string]any{"message": Message{ID: fmt.Sprintf("m-%04d", index), Role: "tool", Category: "files", Content: content}})); err != nil {
			t.Fatal(err)
		}
	}
	started := time.Now()
	result, err := writers.ReadChatHistory("large-chat", "LAST-100MB-NEEDLE", 0, 5)
	if err != nil {
		t.Fatal(err)
	}
	limit := time.Second
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, setting := range info.Settings {
			if setting.Key == "-race" && setting.Value == "true" {
				limit = 5 * time.Second
				break
			}
		}
	}
	if elapsed := time.Since(started); elapsed >= limit {
		t.Fatalf("100 MB search took %v", elapsed)
	}
	if len(result.Entries) != 1 || result.Entries[0].ID != "m-1599" {
		t.Fatalf("entries=%+v", result.Entries)
	}
	if result.ScannedBytes < 100*1024*1024 || result.PeakRecordBytes > 128*1024 {
		t.Fatalf("streaming proof=%+v", result)
	}
}

func TestLogRetentionBoundsCountAndAgeAndKeepsNewestKind2pd(t *testing.T) {
	dir, now := t.TempDir(), time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	kinds := []string{"Agent_b", "installer", "startup", "crash", "chat"}
	newest := map[string]string{}
	for i := 0; i < 500; i++ {
		kind := kinds[i%len(kinds)]
		path := filepath.Join(dir, kind+"-"+fmt.Sprintf("%03d", i)+".log")
		if err := os.WriteFile(path, []byte("fixture\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		at := now.Add(-time.Duration(500-i) * 24 * time.Hour)
		_ = os.Chtimes(path, at, at)
		newest[kind] = path
	}
	writers := testWriters(t, dir)
	if err := writers.Close(); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) > 128 {
		t.Fatalf("retained %d logs, want at most 128", len(entries))
	}
	for kind, path := range newest {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("newest %s log was removed", kind)
		}
	}
}

func TestCloseSessionReleasesWriter(t *testing.T) {
	writers := testWriters(t, t.TempDir())
	t.Cleanup(func() { _ = writers.Close() })
	path := testSession(t, writers, "main")
	if err := writers.Write(New(ToolResult, "main", "run", map[string]any{"ok": true})); err != nil {
		t.Fatal(err)
	}
	if err := writers.CloseSession("main"); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatalf("session log remained open: %v", err)
	}
}

func TestWriteReturnsMarshalFailure(t *testing.T) {
	writers := testWriters(t, t.TempDir())
	t.Cleanup(func() { _ = writers.Close() })
	if err := writers.Write(New(Error, "", "", make(chan int))); err == nil {
		t.Fatal("unsupported event data was reported as persisted")
	}
}

func TestWritersIndexCompactedHistoryWithoutRetainingBodies(t *testing.T) {
	writers := testWriters(t, t.TempDir())
	t.Cleanup(func() { _ = writers.Close() })
	testSession(t, writers, "main")
	ok := true
	call := Message{ID: "m-1", Role: "assistant", Category: "history", Turn: 1, ToolCalls: []ToolCall{{ID: "call-1", Name: "read_file", Arguments: `{"path":"app.css","offset":1,"content":"secret"}`}}}
	result := Message{ID: "m-2", Role: "tool", Category: "files", Turn: 1, ToolCallID: "call-1", Name: "read_file", Content: "complete recorded body", OK: &ok}
	for _, message := range []Message{call, result} {
		if err := writers.Write(New(MessageAppended, "main", "run", map[string]any{"message": message})); err != nil {
			t.Fatal(err)
		}
	}
	if err := writers.Write(New(MessageUpdated, "main", "run", map[string]any{"id": "m-2", "patch": map[string]any{"content": "[elided]", "elided": true}})); err != nil {
		t.Fatal(err)
	}
	if err := writers.Write(New(Compaction, "main", "run", map[string]any{"kind": "summarize", "summary_message_id": "m-3", "affected_ids": []string{"m-1", "m-2"}})); err != nil {
		t.Fatal(err)
	}

	manifest, err := writers.ResolveHistory("main", "latest")
	if err != nil || manifest.Kind != "manifest" || len(manifest.Entries) != 2 {
		t.Fatalf("manifest=%+v err=%v", manifest, err)
	}
	if got := manifest.Entries[0].Calls[0].Arguments; strings.Contains(got, "secret") || !strings.Contains(got, "[omitted]") {
		t.Fatalf("manifest arguments were not sanitized: %s", got)
	}
	lookup, err := writers.ResolveHistory("main", "m-2")
	if err != nil || lookup.Message.Content != "complete recorded body" || lookup.Message.Elided {
		t.Fatalf("lookup=%+v err=%v", lookup, err)
	}
	for _, record := range writers.history["main"].records {
		if record.meta.Content != "" || record.full != nil {
			t.Fatalf("active index retained a message body: %+v", record)
		}
	}
}

func TestOpenSessionResetsHistoryIndex(t *testing.T) {
	writers := testWriters(t, t.TempDir())
	t.Cleanup(func() { _ = writers.Close() })
	testSession(t, writers, "main")
	if err := writers.Write(New(MessageAppended, "main", "run", map[string]any{"message": Message{ID: "m-1", Role: "tool", Content: "old"}})); err != nil {
		t.Fatal(err)
	}
	testSession(t, writers, "main")
	if _, err := writers.ResolveHistory("main", "m-1"); err == nil {
		t.Fatal("history survived session log reset")
	}
}

func TestRotateSessionReturnsExactPredecessorBoundary(t *testing.T) {
	writers := testWriters(t, t.TempDir())
	t.Cleanup(func() { _ = writers.Close() })
	first, predecessor, err := writers.RotateSession("main")
	if err != nil || predecessor.Offset != 0 {
		t.Fatalf("first=%s predecessor=%+v err=%v", first, predecessor, err)
	}
	cursor, err := writers.WriteRecord(New(MessageQueued, "main", "", map[string]any{"position": 1}))
	if err != nil {
		t.Fatal(err)
	}
	second, predecessor, err := writers.RotateSession("main")
	if err != nil {
		t.Fatal(err)
	}
	if first == second || predecessor.Generation != cursor.Generation || predecessor.Offset != cursor.Offset {
		t.Fatalf("first=%s second=%s cursor=%+v predecessor=%+v", first, second, cursor, predecessor)
	}
}

func TestHistorySummaryRefExcludesUnrelatedElision(t *testing.T) {
	index := newHistoryIndex()
	for _, message := range []Message{
		{ID: "m-1", Role: "tool", Content: "first"},
		{ID: "m-2", Role: "tool", Content: "second"},
		{ID: "m-3", Role: "tool", Content: "unrelated"},
		{ID: "s-1", Role: "user", Category: "summary", Content: "first summary"},
		{ID: "s-2", Role: "user", Category: "summary", Content: "second summary"},
	} {
		index.append(message, historyLocation{}, true)
	}
	index.compact("s-1", []string{"m-1"})
	index.compact("s-2", []string{"s-1", "m-2"})
	index.elided["m-3"] = true

	branch, err := index.resolveReplay("s-1")
	if err != nil || len(branch.Entries) != 1 || branch.Entries[0].Ref != "m-1" {
		t.Fatalf("summary branch=%+v err=%v", branch, err)
	}
	latest, err := index.resolveReplay("latest")
	if err != nil || len(latest.Entries) != 4 {
		t.Fatalf("latest=%+v err=%v", latest, err)
	}
}

func TestDeleteOperationalPathsReportsOnlyFilesItRemoved(t *testing.T) {
	root := t.TempDir()
	existing := filepath.Join(root, "existing.jsonl")
	missing := filepath.Join(root, "missing.jsonl")
	if err := os.WriteFile(existing, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	removed, err := DeleteOperationalPaths([]string{missing, existing})
	if err != nil || len(removed) != 1 || removed[0] != existing {
		t.Fatalf("removed=%v err=%v", removed, err)
	}
}

func TestRequestLookupW02yo(t *testing.T) {
	w := testWriters(t, t.TempDir())
	defer w.Close()
	testSession(t, w, "main")
	if err := w.Write(New(SessionCreated, "main", "", map[string]any{})); err != nil {
		t.Fatal(err)
	}
	for n := 0; n < 10000; n++ {
		if err := w.Write(New(MessageAppended, "main", "", map[string]any{"message": Message{ID: fmt.Sprint("m", n), Role: "user", Content: fmt.Sprint("fixture ", n), Category: "history"}})); err != nil {
			t.Fatal(err)
		}
	}
	started := time.Now()
	_, found, err := w.SearchChatMessage("main", "fixture 9999")
	elapsed := time.Since(started)
	if err != nil || !found {
		t.Fatal(found, err)
	}
	t.Logf("existing journal scan, 10000 messages: %s", elapsed)
}

func TestSubmittedRequestIndex2yo(t *testing.T) {
	root := t.TempDir()
	w := testWriters(t, root)
	testSession(t, w, "main")
	if err := w.Write(New(SessionCreated, "main", "", map[string]any{})); err != nil {
		t.Fatal(err)
	}
	for n := 0; n < 10000; n++ {
		if err := w.Write(New(MessageAppended, "main", "", map[string]any{"message": Message{ID: fmt.Sprint("m", n), RequestID: fmt.Sprintf("%032x", n), Role: "user", Content: "fixture", Category: "history"}})); err != nil {
			t.Fatal(err)
		}
	}
	for pass := 0; pass < 2; pass++ {
		started := time.Now()
		for n := 0; n < 10000; n++ {
			if found, err := w.SubmittedRequest("main", fmt.Sprintf("%032x", n)); err != nil || !found {
				t.Fatal("request missing", n)
			}
		}
		elapsed := time.Since(started)
		t.Logf("10000 journaled requests, restart=%v: lookup mean=%s total=%s", pass == 1, elapsed/10000, elapsed)
		if elapsed/10000 > 20*time.Millisecond {
			t.Fatal("lookup above 20ms")
		}
		w.Close()
		if pass == 0 {
			w = testWriters(t, root)
			testSession(t, w, "main")
		}
	}
}

// Item 30u: a late event for a chat with no journal starts none; only the record
// that creates a chat does, and later events append to it.
func TestDurableJournalStartsOnlyAtSessionCreated30u(t *testing.T) {
	writers := testWriters(t, filepath.Join(t.TempDir(), "logs"))
	defer writers.Close()
	journal := filepath.Join(writers.ChatDir(), "s4.jsonl")
	if err := writers.Write(New(MessageAppended, "s4", "r1", map[string]any{"message": map[string]any{"id": "m-1"}})); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(journal); !os.IsNotExist(err) {
		t.Fatalf("a late event started a journal: %v", err)
	}
	for _, kind := range []string{SessionCreated, MessageAppended} {
		if err := writers.Write(New(kind, "s4", "", map[string]any{})); err != nil {
			t.Fatal(err)
		}
	}
	if data, err := os.ReadFile(journal); err != nil || strings.Count(string(data), "\n") != 2 || !strings.Contains(strings.SplitN(string(data), "\n", 2)[0], SessionCreated) {
		t.Fatalf("journal %q: %v", data, err)
	}
}
