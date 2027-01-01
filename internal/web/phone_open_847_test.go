package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"harness/internal/projection"
)

// Set AGENTB_OPEN_REPLAY to the journal directory and AGENTB_OPEN_IDS to a
// comma-separated set of session IDs. Only byte counts and timings leave the test.
func TestPhoneOpenReplay847(t *testing.T) {
	dir := os.Getenv("AGENTB_OPEN_REPLAY")
	if dir == "" {
		t.Skip("local replay")
	}
	now, err := time.Parse(time.RFC3339, os.Getenv("AGENTB_OPEN_AT"))
	if err != nil {
		t.Fatal(err)
	}
	server, _, writers, _, _, root := consoleServer(t)
	defer writers.Close()
	var requests [][3]appRequestUnit
	for index, rawID := range bytes.Split([]byte(os.Getenv("AGENTB_OPEN_IDS")), []byte(",")) {
		id := string(rawID)
		if filepath.Base(id) != id {
			t.Fatal("invalid ID")
		}
		file := id + ".jsonl"
		raw, err := os.ReadFile(filepath.Join(dir, file))
		if err != nil {
			t.Fatal("read failed")
		}
		var offsets [3]int64
		at := 0
		for at < len(raw) {
			end := bytes.IndexByte(raw[at:], '\n')
			if end < 0 {
				break
			}
			var row struct {
				At time.Time `json:"ts"`
			}
			if json.Unmarshal(raw[at:at+end], &row) != nil {
				t.Fatal("invalid record")
			}
			at += end + 1
			if row.At.After(now) {
				break
			}
			for i, age := range []time.Duration{0, 30 * time.Minute, 5 * time.Hour} {
				if !row.At.After(now.Add(-age)) {
					offsets[i] = int64(at)
				}
			}
		}
		path := filepath.Join(root, file)
		if offsets[2] == 0 || os.WriteFile(path, raw[:offsets[0]], 0600) != nil {
			t.Fatal("missing replay range")
		}
		state, err := projection.ProjectFileState(path, offsets[0])
		if err != nil {
			t.Fatalf("project %d failed", index)
		}
		state.LogPath = path
		server.projector.SeedChatList(projection.Snapshot{ID: id}, func() (projection.Snapshot, error) { return state, nil })
		if _, _, ok := server.openProjectedChat(id); !ok {
			t.Fatal("warm failed")
		}
		var set [3]appRequestUnit
		for i, off := range offsets {
			body, _ := json.Marshal(map[string]any{"session_id": id, "have": projection.Cursor{Generation: file, Offset: off}})
			set[i] = appRequestUnit{V: 1, Kind: "request", ID: fmt.Sprint(index, "-", i), Route: "chat.open", Body: body}
		}
		requests = append(requests, set)
		t.Logf("copy %d offsets %v", index, offsets)
	}
	run := func(index, age int, group string) {
		start := time.Now()
		answer := server.dispatchChatOpen(requests[index][age], nil)
		took := time.Since(start)
		var unit appResponseUnit
		if json.Unmarshal(answer, &unit) != nil || unit.Status != 200 {
			t.Errorf("failed replay %d status %d", index, unit.Status)
		}
		t.Logf("%s %d age=%d ms=%.2f bytes=%d", group, index, age, float64(took.Microseconds())/1000, len(answer))
		if took >= 200*time.Millisecond {
			t.Errorf("over 200ms %d age=%d", index, age)
		}
	}
	for age := range 3 {
		for i := range requests {
			run(i, age, "single")
		}
	}
	var wg sync.WaitGroup
	for i := 0; i < min(len(requests), 4); i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			age := 0
			if i == 0 {
				age = 2
			}
			run(i, age, "group")
		}()
	}
	wg.Wait()
}
