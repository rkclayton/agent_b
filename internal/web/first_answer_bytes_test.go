package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"harness/internal/events"
	"harness/internal/projection"
	"harness/internal/recorder"
)

func TestLargeStoreFirstAnswersAreBounded2qc(t *testing.T) {
	server := measuredServer(t, 30, 3000)
	state := httptest.NewRecorder()
	server.state(state, httptest.NewRequest(http.MethodGet, "/api/state?session=chat-0", nil))
	if got := state.Body.Len(); got > 1<<20 {
		t.Fatalf("/api/state = %d bytes, want <= %d", got, 1<<20)
	}
	opening := jsonSize(t, events.New(events.Snapshot, "", "", server.openingSnapshot(server.projector.CurrentSnapshot(), false)))
	if opening > 64<<10 {
		t.Fatalf("opening events frame = %d bytes, want <= %d", opening, 64<<10)
	}
}

func TestStateDefersTenLargeToolResults2zs(t *testing.T) {
	server := measuredServer(t, 1, 0)
	body := strings.Repeat("z", (1<<20)-len("full result tail")) + "full result tail"
	for index := range 10 {
		call := fmt.Sprintf("fixture-%d", index)
		server.bus.Publish(events.New(events.ToolCallEvent, "chat-0", "run", map[string]any{
			"call_id": call, "name": "read_file", "args": map[string]any{"path": "fixture.txt"},
		}))
		server.bus.Publish(events.New(events.ToolResult, "chat-0", "run", map[string]any{
			"call_id": call, "name": "read_file", "ok": true, "preview": "result preview", "ms": 10,
		}))
		server.bus.Publish(events.New(events.MessageAppended, "chat-0", "run", map[string]any{
			"message": events.Message{ID: call, Role: "tool", ToolCallID: call, Content: body},
		}))
	}
	state := httptest.NewRecorder()
	var stateBucket atomic.Int64
	server.app.SetSink(func(event string, data map[string]any) {
		if event == events.PageHealth {
			bucket, _ := data["state_bytes"].(int64)
			stateBucket.Store(bucket)
		}
	})
	start := time.Now()
	server.state(state, httptest.NewRequest(http.MethodGet, "/api/state?session=chat-0", nil))
	t.Logf("ten 1 MiB tool results: state %d bytes in %v", state.Body.Len(), time.Since(start))
	if state.Code != http.StatusOK || state.Body.Len() > 512<<10 || strings.Contains(state.Body.String(), "full result tail") {
		t.Fatalf("state status=%d bytes=%d, want 200 and at most 512 KiB without full bodies", state.Code, state.Body.Len())
	}
	if !strings.Contains(state.Body.String(), `"content_bytes":1048576`) || !strings.Contains(state.Body.String(), "result preview") {
		t.Fatal("state lost the deferred result size or preview")
	}
	server.app.SendNow()
	if got, want := stateBucket.Load(), recorder.Bucket(int64(state.Body.Len())); got != want || got >= 2<<20 {
		t.Fatalf("page-health state bytes=%d, want %d and under 2 MiB", got, want)
	}
	history := httptest.NewRecorder()
	server.session(history, httptest.NewRequest(http.MethodGet, "/api/sessions/chat-0/history?before=10", nil))
	if history.Code != http.StatusOK || strings.Contains(history.Body.String(), "full result tail") {
		t.Fatalf("history status=%d bytes=%d", history.Code, history.Body.Len())
	}
	result := httptest.NewRecorder()
	server.session(result, httptest.NewRequest(http.MethodGet, "/api/sessions/chat-0/tool-result?key=tool%3Afixture-0", nil))
	var detail struct{ Content string }
	if err := json.Unmarshal(result.Body.Bytes(), &detail); err != nil || result.Code != http.StatusOK || detail.Content != body {
		t.Fatalf("result status=%d bytes=%d", result.Code, result.Body.Len())
	}
}

func TestPhoneListIgnoresTranscriptSize2z2(t *testing.T) {
	var smallBytes int
	for _, size := range []int{32, 4 << 20} {
		server := measuredServer(t, 4, 0)
		content := strings.Repeat("x", size)
		for chat := 0; chat < 4; chat++ {
			for step := 0; step < 8; step++ {
				server.bus.Publish(events.New(events.MessageAppended, fmt.Sprintf("chat-%d", chat), "fixture", map[string]any{
					"message": events.Message{ID: fmt.Sprint(step), Role: "tool", ToolCallID: fmt.Sprint(step), Content: content},
				}))
			}
		}
		for _, route := range []string{"state", "chat.list.page"} {
			raw := server.dispatchAppMessage("fixture", []byte(fmt.Sprintf(`{"v":1,"kind":"request","id":"list","route":%q,"body":{"n":200}}`, route)), newPhoneStreamState())
			var response appResponseUnit
			if err := json.Unmarshal(raw, &response); err != nil || response.Status != 200 {
				t.Fatalf("%s: status=%d error=%v", route, response.Status, err)
			}
			var page struct {
				Sessions map[string]projection.Snapshot `json:"sessions"`
			}
			if err := json.Unmarshal(response.Body, &page); err != nil || len(page.Sessions) != 4 {
				t.Fatalf("%s: rows=%d error=%v", route, len(page.Sessions), err)
			}
			for _, row := range page.Sessions {
				if len(row.Messages)+len(row.Chat)+len(row.Timeline) != 0 {
					t.Errorf("%s contains transcript rows", route)
				}
			}
			if len(raw) > 64<<10 || strings.Contains(string(raw), content) {
				t.Fatalf("%s includes transcript: %d bytes", route, len(raw))
			}
			if size == 32 && route == "state" {
				smallBytes = len(raw)
			} else if len(raw) > smallBytes*2 {
				t.Errorf("%s = %d bytes, small state = %d", route, len(raw), smallBytes)
			}
			t.Logf("tool results=%d bytes route=%s response=%d bytes", size*32, route, len(raw))
		}
		if size == 32 {
			raw := server.dispatchAppMessage("fixture", []byte(`{"v":1,"kind":"request","id":"open","route":"resync","body":{"session_id":"chat-0"}}`), newPhoneStreamState())
			if !strings.Contains(string(raw), content) {
				t.Error("explicit resync lost the selected transcript")
			}
		}
	}
}

func TestLargeStorePhoneJoinAndReconnectAreBounded2qc(t *testing.T) {
	server := measuredServer(t, 30, 3000)
	resume := map[string]projection.Snapshot{}
	join, joinKinds := streamInitialUnits(t, server, 31, resume)
	if join > 1<<20 {
		t.Fatalf("phone join = %d bytes, want <= %d", join, 1<<20)
	}
	t.Logf("2qk full bound: 30 chats x 3000 records join=%d bytes", join)
	if len(joinKinds) != 31 || joinKinds[0] != "event" || strings.Join(joinKinds[1:], ",") != strings.Repeat("snapshot,", 29)+"snapshot" {
		t.Fatalf("join kinds = %v", joinKinds)
	}
	for index := 0; index < 10; index++ {
		server.bus.Publish(events.New(events.MessageAppended, "chat-0", "run", map[string]any{"message": map[string]any{
			"id": fmt.Sprintf("new-%d", index), "role": "assistant", "content": "new entry",
		}}))
	}
	reconnect, reconnectKinds := streamInitialUnits(t, server, 11, resume)
	if reconnect > 64<<10 {
		t.Fatalf("phone reconnect = %d bytes, want <= %d", reconnect, 64<<10)
	}
	if reconnectKinds[0] != "event" {
		t.Fatalf("reconnect first kind = %q, want folder-list event", reconnectKinds[0])
	}
	for _, kind := range reconnectKinds[1:] {
		if kind != "patch" {
			t.Fatalf("reconnect resent %q instead of changes only", kind)
		}
	}
}

func TestLargeStorePageHealthStaysWithinBudget2qc(t *testing.T) {
	server := measuredServer(t, 30, 3000)
	state := httptest.NewRecorder()
	server.state(state, httptest.NewRequest(http.MethodGet, "/api/state?session=chat-0", nil))
	health := httptest.NewRecorder()
	server.pageHealth(health, httptest.NewRequest(http.MethodPost, "/api/page-health", strings.NewReader(`{"freeze_ms":499,"settings_pages":{}}`)))
	if health.Code != http.StatusNoContent {
		t.Fatalf("page health status = %d", health.Code)
	}
	got := map[string]map[string]any{}
	server.app.SetSink(func(kind string, data map[string]any) { got[kind] = data })
	server.app.SendNow()
	page := got[events.PageHealth]
	if page["state_bytes"].(int64) > 1<<20 || page["longest_freeze_ms"].(int) > 500 {
		t.Fatalf("page.health = %#v", page)
	}
}

func TestThreeThousandEntryChatPagesBackToItsFirstEntry2qc(t *testing.T) {
	server := measuredServer(t, 1, 3000)
	total := len(server.projector.CurrentSnapshot()["chat-0"].Chat)
	before, seen := total, 0
	for before > 0 {
		response := httptest.NewRecorder()
		server.session(response, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/sessions/chat-0/history?before=%d", before), nil))
		if response.Code != http.StatusOK {
			t.Fatalf("history at %d: %d %s", before, response.Code, response.Body.String())
		}
		var page struct {
			Start, Before, Total int
			Chat                 []projection.ChatEntry
		}
		if err := json.NewDecoder(response.Body).Decode(&page); err != nil {
			t.Fatal(err)
		}
		if len(page.Chat) != min(50, before) || page.Before != before || page.Total != total {
			t.Fatalf("page at %d = start %d before %d total %d rows %d", before, page.Start, page.Before, page.Total, len(page.Chat))
		}
		seen += len(page.Chat)
		before = page.Start
	}
	if seen != total || total != 1500 {
		t.Fatalf("paged entries = %d, projected total = %d, want 1500 rows from 3000 message events", seen, total)
	}
}

func streamInitialUnits(t *testing.T, server *Server, want int, resume map[string]projection.Snapshot) (int, []string) {
	t.Helper()
	device := &recordingDevice{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { server.streamUnitsToDeviceResuming(ctx, device, resume); close(done) }()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		device.mu.Lock()
		count := len(device.units)
		device.mu.Unlock()
		if count >= want {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
	device.mu.Lock()
	defer device.mu.Unlock()
	if len(device.units) < want {
		t.Fatalf("phone got %d initial units, want at least %d", len(device.units), want)
	}
	total, kinds := 0, make([]string, 0, len(device.units))
	for _, unit := range device.units {
		encoded, err := appCanonical(unit)
		if err != nil {
			t.Fatal(err)
		}
		total += len(encoded)
		kinds = append(kinds, fmt.Sprint(unit["kind"]))
	}
	return total, kinds
}

// Item 2pv (a): WHAT THE PAGE IS SENT AT THE START, in bytes, against what its first
// screen shows. A measurement, not a gate: one logged row per size. Always-run, about
// twenty-five seconds. What a phone is sent is measured through the public broker by
// TestLivePhoneJoinBytes2pv in internal/broker, which is opt-in.
func TestFirstAnswerBytesPage2pv(t *testing.T) {
	for _, size := range []struct {
		name          string
		chats, events int
	}{{"small", 3, 300}, {"large", 30, 3000}} {
		server := measuredServer(t, size.chats, size.events)
		// The page asks twice at the start: /api/events opens with this snapshot frame,
		// and /api/state answers from the live cut the subscription initialized.
		sessions, _, unsubscribe, err := server.projector.SubscribeSnapshot(server.projector.Sources())
		if err != nil {
			t.Fatal(err)
		}
		unsubscribe()
		events0 := jsonSize(t, events.New(events.Snapshot, "", "", server.snapshotWithSessions(sessions, false)))
		page := jsonSize(t, server.snapshot())
		// The first screen: the chat list (every chat's own fields) and the selected
		// chat's newest screenful. Fifty entries is more than one screen shows.
		firstScreen := make(map[string]projection.Snapshot, len(sessions))
		for id, snapshot := range sessions {
			keep := 0
			if id == "chat-0" {
				keep = 50
			}
			snapshot.Timeline = snapshot.Timeline[len(snapshot.Timeline)-min(keep, len(snapshot.Timeline)):]
			snapshot.Chat = snapshot.Chat[len(snapshot.Chat)-min(keep, len(snapshot.Chat)):]
			snapshot.Messages = snapshot.Messages[len(snapshot.Messages)-min(keep, len(snapshot.Messages)):]
			firstScreen[id] = snapshot
		}
		needed := jsonSize(t, server.snapshotWithSessions(firstScreen, false))
		t.Logf("2pv page %-5s chats=%d chat_entries=%d state_bytes=%d events_first_frame_bytes=%d first_screen_bytes=%d (%.2f%%)", size.name, len(sessions), len(sessions["chat-0"].Chat), page, events0, needed, 100*float64(needed)/float64(page))
	}
}

// measuredServer holds chats of entries messages each, the user and the agent taking
// turns, projected as the instance projects its journals.
func measuredServer(t *testing.T, chats, entries int) *Server {
	t.Helper()
	writers, err := events.NewWriters(filepath.Join(t.TempDir(), "logs"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writers.Close() })
	store, bus := projection.NewStore(), events.NewBus()
	bus.SetDurableSink(writers.WriteRecord, store.Apply, store.MarkStale)
	for chat := 0; chat < chats; chat++ {
		id := fmt.Sprintf("chat-%d", chat)
		if _, err := writers.OpenSession(id); err != nil {
			t.Fatal(err)
		}
		bus.Publish(events.New(events.SessionCreated, id, "", map[string]any{"session": map[string]any{"id": id, "label": id, "run": map[string]any{"status": "idle"}, "tools": []any{}, "messages": []any{}}}))
		for index := 0; index < entries; index++ {
			bus.Publish(events.New(events.MessageAppended, id, "run", map[string]any{"message": map[string]any{
				"id": fmt.Sprintf("m%d", index), "role": []string{"user", "assistant"}[index%2], "content": "fixture"}}))
		}
	}
	root := t.TempDir()
	cfg := sizedConfig(root, 1)
	server := newTestServer(t, &cfg, filepath.Join(root, "harness.json"), t.TempDir(), RuntimeRoots{Application: t.TempDir(), Data: t.TempDir(), Profile: t.TempDir(), Workspace: root}, bus)
	server.SetProjection(store, writers)
	if _, err := store.Snapshot(writers.SessionCursors()); err != nil {
		t.Fatal(err)
	}
	return server
}

// Item 309: about 100 MB of chats. A phone's join, and its rejoin after a long run it
// missed, are each under 1 MiB, and the PC never goes quiet while it builds them.
func TestPhoneJoinOfHundredMegabytesIsBounded309(t *testing.T) {
	server := measuredServer(t, 50, 0)
	tool := func(chat, index int, size int) {
		id := fmt.Sprintf("chat-%d", chat)
		call := fmt.Sprintf("call-%d-%d", chat, index)
		server.bus.Publish(events.New(events.ToolCallEvent, id, "run", map[string]any{"call_id": call, "name": "read_file", "args": map[string]any{"path": "fixture.txt"}}))
		server.bus.Publish(events.New(events.ToolResult, id, "run", map[string]any{"call_id": call, "name": "read_file", "ok": true, "preview": strings.Repeat("p", size), "ms": 1}))
		server.bus.Publish(events.New(events.MessageAppended, id, "run", map[string]any{"message": events.Message{ID: call, Role: "tool", ToolCallID: call, Content: strings.Repeat("z", size)}}))
	}
	for chat := range 50 {
		for index := range 4 {
			tool(chat, index, 256<<10)
		}
	}
	join := func(what string, resume map[string]projection.Snapshot) {
		t.Helper()
		device := &recordingDevice{}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		started := time.Now()
		go func() { server.streamUnitsToDeviceResuming(ctx, device, resume); close(done) }()
		for last := -1; ; time.Sleep(200 * time.Millisecond) {
			device.mu.Lock()
			count := len(device.units)
			device.mu.Unlock()
			if count == last {
				break
			}
			last = count
		}
		cancel()
		<-done
		device.mu.Lock()
		defer device.mu.Unlock()
		bytes, silence, previous := map[string]int{}, time.Duration(0), started
		total := 0
		for index, unit := range device.units {
			encoded, _ := appCanonical(unit)
			bytes[fmt.Sprint(unit["kind"])] += len(encoded)
			total += len(encoded)
			silence, previous = max(silence, device.at[index].Sub(previous)), device.at[index]
		}
		t.Logf("309 %s: units=%d bytes=%d by kind=%v longest silence=%v", what, len(device.units), total, bytes, silence.Round(time.Millisecond))
		var health map[string]any
		server.app.SetSink(func(kind string, fields map[string]any) {
			if kind == events.LinkHealth {
				health = fields
			}
		})
		server.app.SendNow()
		parts, ok := health["join_parts"].(map[string]int64)
		if !ok || parts["list"] <= 0 || parts["snapshots"] != recorder.Bucket(int64(bytes["snapshot"])) || parts["patches"] != recorder.Bucket(int64(bytes["patch"])) {
			t.Errorf("join parts = %v, wire by kind = %v", parts, bytes)
		}
		t.Logf("link.health for %s: %v", what, health)
		if total > 1<<20 {
			t.Errorf("%s sent %d bytes, want <= %d", what, total, 1<<20)
		}
		if bytes["snapshot"] == 0 && bytes["patch"] == 0 {
			t.Errorf("%s drew no chat", what)
		}
	}
	resume := map[string]projection.Snapshot{}
	join("join", resume)
	for index := range 40 {
		tool(0, 100+index, 512<<10)
	}
	join("rejoin after a 40 MB run", resume)
}

// Item 309: a phone holds one incomplete unit and resyncs on a gap, so a large answer and
// a large streamed patch, sent at once, never interleave their parts.
func TestPartsOfTwoUnitsNeverInterleave309(t *testing.T) {
	server := measuredServer(t, 1, 0)
	recorded, live := &recordingDevice{}, newPhoneStreamState()
	device := slowDevice{recorded} // a part takes time on a real link
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		server.streamUnitsToDeviceOpening(ctx, device, map[string]projection.Snapshot{}, live)
		close(done)
	}()
	time.Sleep(200 * time.Millisecond)
	pad := strings.Repeat("y", 9<<20)
	answer := []byte(`{"v":1,"kind":"response","id":"big","status":200,"body":{"pad":"` + pad + `"}}`)
	for round := range 3 {
		server.bus.Publish(events.New(events.MessageAppended, "chat-0", "run", map[string]any{"message": events.Message{ID: fmt.Sprint("m", round), Role: "tool", ToolCallID: "c", Content: pad}}))
		for start := len(recorded.units); ; time.Sleep(time.Millisecond) {
			recorded.mu.Lock()
			grew := len(recorded.units) > start
			recorded.mu.Unlock()
			if grew {
				break
			}
		}
		deliverPhoneAnswer(device, server, "big", answer, live) // while the patch's parts go
		time.Sleep(time.Second)
	}
	time.Sleep(time.Second)
	cancel()
	<-done
	recorded.mu.Lock()
	defer recorded.mu.Unlock()
	parts, gaps := 0, 0
	for index, unit := range recorded.units {
		if unit["kind"] != "part" {
			continue
		}
		parts++
		if at, _ := unit["index"].(float64); at > 0 {
			previous := recorded.units[index-1]
			if previous["unit_id"] != unit["unit_id"] || previous["index"].(float64) != at-1 {
				gaps++
			}
		}
	}
	t.Logf("309 interleave: units=%d parts=%d gaps=%d", len(recorded.units), parts, gaps)
	if parts == 0 || gaps != 0 {
		t.Fatalf("parts=%d, %d arrived after another unit's part", parts, gaps)
	}
}

type slowDevice struct{ *recordingDevice }

func (d slowDevice) Deliver(plaintext []byte) error {
	time.Sleep(5 * time.Millisecond)
	return d.recordingDevice.Deliver(plaintext)
}
