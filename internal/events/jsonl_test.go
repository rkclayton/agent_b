package events

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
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

// Item 386: a run's requests are logged as changes and rebuilt byte for byte; the first of a
// run and the first after a compaction are whole; streamed chunks are written as before.
func TestRunLogWritesRequestChangesAndRebuildsThem386(t *testing.T) {
	writers := testWriters(t, t.TempDir())
	t.Cleanup(func() { _ = writers.Close() })
	path := testSession(t, writers, "s1")
	seq := int64(0)
	write := func(kind, run string, data any, body any) {
		seq++
		event := New(kind, "s1", run, data)
		event.Seq, event.Body = seq, body
		if _, err := writers.WriteRetainedRecord(event, Event{}); err != nil {
			t.Fatal(err)
		}
	}
	var sent [][]byte
	messages := []any{map[string]any{"role": "system", "content": "rules <&>"}}
	request := func(run string, max int) {
		messages = append(messages, map[string]any{"role": "user", "content": fmt.Sprintf("step %d %s", len(messages), strings.Repeat("y", 2000))})
		body := map[string]any{"model": "m", "max_tokens": max, "messages": append([]any(nil), messages...), "tools": []any{map[string]any{"name": "read_file"}}}
		if max == 7 {
			delete(body, "tools")
		}
		encoded, _ := json.Marshal(body)
		sent = append(sent, encoded)
		write(ModelRequest, run, map[string]any{"turn": len(sent)}, body)
	}
	write(RunStarted, "r1", map[string]any{}, nil)
	for turn := 1; turn <= 6; turn++ {
		request("r1", 1000+turn)
		for chunk := 0; chunk < 50; chunk++ {
			write(ModelDelta, "r1", map[string]any{"turn": turn, "kind": "content", "text": "ab"}, nil)
		}
		if turn == 3 {
			write(ModelRetry, "r1", map[string]any{"reason": "model_connection"}, nil)
			continue
		}
		write(ModelResponse, "r1", map[string]any{"turn": turn, "content": strings.Repeat("ab", 50)}, nil)
	}
	request("r1", 7)
	write(Compaction, "r1", map[string]any{"kind": "fresh"}, nil)
	messages = messages[:1]
	request("r1", 2000)
	request("r1", 2001)
	write(RunStopped, "r1", map[string]any{"reason": "done"}, nil)
	request("r2", 3000)
	if err := writers.CloseSession("s1"); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var whole, deltas, chunks int
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var record struct {
			Type string         `json:"type"`
			Data map[string]any `json:"data"`
			Body map[string]any `json:"body"`
		}
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatal(err)
		}
		switch {
		case record.Type == ModelRequest && record.Body["delta_of"] != nil:
			deltas++
		case record.Type == ModelRequest:
			whole++
		case record.Type == ModelDelta:
			chunks++
		}
	}
	// whole: the run's first, the first after the compaction, the next run's first.
	if whole != 3 || deltas != 7 || chunks != 300 {
		t.Fatalf("whole %d deltas %d chunks %d", whole, deltas, chunks)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	rebuilt, err := RebuildRequests(file)
	if err != nil {
		t.Fatal(err)
	}
	if len(rebuilt) != len(sent) {
		t.Fatalf("rebuilt %d of %d requests", len(rebuilt), len(sent))
	}
	for index := range sent {
		if !bytes.Equal(rebuilt[index].Body, sent[index]) {
			t.Fatalf("request %d differs:\n%s\n%s", index, rebuilt[index].Body, sent[index])
		}
	}
}

// Item 386's measurement: AGENTB_REPLAY_LOG names a copy of a recorded run log. Its events are
// written again through the run log writer; the test prints both sizes and rebuilds every
// request byte for byte against the recording.
func TestRunLogReplayOfARecordedRun386(t *testing.T) {
	source := os.Getenv("AGENTB_REPLAY_LOG")
	if source == "" {
		t.Skip("AGENTB_REPLAY_LOG names no recorded run log")
	}
	input, err := os.Open(source)
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	info, _ := input.Stat()
	writers := testWriters(t, t.TempDir())
	t.Cleanup(func() { _ = writers.Close() })
	opened := map[string]string{}
	var sent [][]byte
	decoder := json.NewDecoder(bufio.NewReaderSize(input, 1<<20))
	for {
		// The body is carried as the bytes that were sent, so the comparison is with them.
		var recorded struct {
			Event
			Body json.RawMessage `json:"body"`
		}
		if err := decoder.Decode(&recorded); err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		event := recorded.Event
		if len(recorded.Body) > 0 {
			event.Body = recorded.Body
		}
		if event.SessionID != "" && opened[event.SessionID] == "" {
			opened[event.SessionID] = testSession(t, writers, event.SessionID)
		}
		if event.Type == ModelRequest && event.Body != nil {
			sent = append(sent, []byte(recorded.Body))
		}
		if _, err := writers.WriteRetainedRecord(event, Event{}); err != nil {
			t.Fatal(err)
		}
	}
	var after int64
	var rebuilt []RebuiltRequest
	for id, path := range opened {
		if err := writers.CloseSession(id); err != nil {
			t.Fatal(err)
		}
		stat, _ := os.Stat(path)
		after += stat.Size()
		file, _ := os.Open(path)
		requests, err := RebuildRequests(file)
		file.Close()
		if err != nil {
			t.Fatal(err)
		}
		rebuilt = append(rebuilt, requests...)
	}
	if len(rebuilt) != len(sent) {
		t.Fatalf("rebuilt %d of %d requests", len(rebuilt), len(sent))
	}
	for index := range sent {
		if !bytes.Equal(rebuilt[index].Body, sent[index]) {
			t.Fatalf("request %d (seq %d) differs", index, rebuilt[index].Seq)
		}
	}
	// The recording itself is a log written before item 386: it still reads, every body whole.
	if _, err := input.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	old, err := RebuildRequests(input)
	if err != nil || len(old) != len(sent) {
		t.Fatalf("old log read %d of %d requests: %v", len(old), len(sent), err)
	}
	for index := range sent {
		if !bytes.Equal(old[index].Body, sent[index]) {
			at := 0
			for at < len(sent[index]) && at < len(old[index].Body) && sent[index][at] == old[index].Body[at] {
				at++
			}
			from, to := max(0, at-60), min(at+60, len(sent[index]), len(old[index].Body))
			t.Fatalf("old request %d (seq %d) differs at byte %d:\n%s\n%s", index, old[index].Seq, at, old[index].Body[from:to], sent[index][from:to])
		}
	}
	t.Logf("replayed %d requests: before %d bytes, after %d bytes (%.2f%%)", len(sent), info.Size(), after, float64(after)*100/float64(info.Size()))
}
