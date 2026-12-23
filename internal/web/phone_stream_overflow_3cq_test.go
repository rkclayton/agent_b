package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"harness/internal/events"
	"harness/internal/projection"
)

// Item 3cq: while a direct route is being set up every send to the phone waits. The bus goes
// on, the phone's bounded queue overflows, and the pin lets the sends go: the stream then
// starts again on the same link. It used to return, which closed the broker connection a few
// milliseconds after "direct route pinned".
func TestTheStreamOutlivesAQueueThatOverflowsBeforeThePin3cq(t *testing.T) {
	server := measuredServer(t, 2, 100)
	device, live := &recordingDevice{}, newPhoneStreamState()
	var mu sync.Mutex
	var pinned chan struct{}
	sink := deviceSinkFunc(func(unit []byte) error {
		mu.Lock()
		wait := pinned
		mu.Unlock()
		if wait != nil {
			<-wait
		}
		return device.Deliver(unit)
	})
	link, drop := context.WithCancel(context.Background())
	ended := make(chan struct{})
	go func() {
		server.streamUnitsToDeviceOpening(link, sink, map[string]projection.Snapshot{}, live)
		close(ended)
	}()
	defer func() { drop(); <-ended }()
	device.waitFor(t, "the join", func(unit map[string]any) bool {
		return unit["kind"] == "snapshot" && unit["session_id"] == "chat-1"
	})
	server.dispatchAppMessage("device-1", []byte(`{"v":1,"kind":"request","id":"open","route":"chat.open","body":{"session_id":"chat-1"}}`), live)
	live.activate()

	setup := make(chan struct{})
	mu.Lock()
	pinned = setup
	mu.Unlock()
	say := func(id string) {
		server.bus.Publish(events.New(events.MessageAppended, "chat-1", "r1", map[string]any{"message": map[string]any{"id": id, "role": "assistant", "content": id}}))
	}
	for index := range 400 {
		say(fmt.Sprintf("during-%d", index))
	}
	close(setup)
	// a phone behind the open chat's cursor sees a patch that does not follow what it holds,
	// and asks for what it missed with that cursor (docs/app-message-v1.md)
	var reopened []byte
	device.waitFor(t, "a patch that shows the open chat its gap", func(unit map[string]any) bool {
		data, _ := unit["data"].(map[string]any)
		operations, _ := data["operations"].([]any)
		if unit["kind"] != "patch" || data["session_id"] != "chat-1" || operations == nil || len(operations) != 0 {
			return false
		}
		if fmt.Sprint(data["previous_cursor"]) != fmt.Sprint(data["cursor"]) {
			t.Fatalf("the marker moves the cursor: %v", data)
		}
		return true
	})
	reopened = server.dispatchAppMessage("device-1", []byte(`{"v":1,"kind":"request","id":"again","route":"chat.open","body":{"session_id":"chat-1"}}`), live)
	live.activate()
	if !bytes.Contains(reopened, []byte(`during-399`)) {
		t.Fatalf("opening the chat again does not bring what was said: %d bytes", len(reopened))
	}
	say("after-the-pin")
	device.waitFor(t, "what is said after the pin", func(unit map[string]any) bool {
		raw, _ := json.Marshal(unit)
		return unit["kind"] == "patch" && bytes.Contains(raw, []byte(`"after-the-pin"`))
	})
	device.mu.Lock()
	snapshots := 0
	for _, unit := range device.units {
		if unit["kind"] == "snapshot" && unit["session_id"] == "chat-1" {
			snapshots++
		}
	}
	device.mu.Unlock()
	if snapshots != 1 {
		t.Fatalf("the open chat got %d join snapshots; one without its transcript would blank it", snapshots)
	}
	select {
	case <-ended:
		t.Fatal("the phone's stream ended, which closes its link")
	case <-time.After(50 * time.Millisecond):
	}
}
