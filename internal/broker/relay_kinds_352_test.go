package broker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// waitingUnits is one unit of every kind § 7.1 keeps off the relay.
func waitingUnits(tag string) map[string][]byte {
	units := map[string][]byte{}
	for _, kind := range RelayWaitingKinds() {
		if kind == "part" {
			units[kind] = []byte(fmt.Sprintf(`{"v":1,"kind":"part","unit_id":"%s0000000000000000000000000000","index":0,"count":2,"total_bytes":4,"sha256":"00","chunk":"AAAA"}`, tag))
			continue
		}
		units[kind] = []byte(fmt.Sprintf(`{"v":1,"kind":"request","id":"%s-%s","route":"%s","body":{}}`, tag, kind, kind))
	}
	return units
}

// recordingHandler answers every request with a response for its id and remembers what ran.
type recordingHandler struct {
	mu  sync.Mutex
	ran []string
}

func (h *recordingHandler) handle(_, plaintext []byte) []byte {
	if strings.Contains(string(plaintext), `"direct.hello"`) {
		return nil
	}
	var head unitHead
	_ = json.Unmarshal(plaintext, &head)
	h.mu.Lock()
	h.ran = append(h.ran, head.Kind+" "+head.Route+" "+head.ID)
	h.mu.Unlock()
	if head.Kind != "request" {
		return nil
	}
	return []byte(fmt.Sprintf(`{"v":1,"kind":"response","id":"%s","status":200,"body":{}}`, head.ID))
}

func (h *recordingHandler) count(substring string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, line := range h.ran {
		if strings.Contains(line, substring) {
			n++
		}
	}
	return n
}

func ciphertextFrames(b *standInBroker, role string) int {
	return b.count(role+" 0x20", b.frames)
}

// Item 352 checks 2 and 3: on the relay neither end sends a unit of a waiting kind —
// the broker carries zero CIPHERTEXT bytes for it — and a carried kind goes as before.
// The device's send says direct_route_required and keeps a handle; the agent's Deliver
// refuses and its DeliverWhenDirect holds.
func TestNoWaitingKindGoesOnTheRelay352(t *testing.T) {
	b := newStandIn(t)
	handler := &recordingHandler{}
	received := make(chan string, 32)
	agent, device := linkDirect(t, b, false, false, handler.handle, func(plaintext []byte) { received <- string(plaintext) })
	for deadline := time.Now().Add(5 * time.Second); agent.Status().State != "phone connected"; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the agent has no session: %+v", agent.Status())
		}
	}
	if agent.Route() != RouteRelay || device.Route() != RouteRelay || agent.Status().Route != RouteRelay {
		t.Fatalf("route agent=%s device=%s shown=%q", agent.Route(), device.Route(), agent.Status().Route)
	}
	deviceBefore, agentBefore := ciphertextFrames(b, "device"), ciphertextFrames(b, "agent")
	for kind, unit := range waitingUnits("d") {
		handle, err := device.SendWithHandle(context.Background(), unit)
		if !errors.Is(err, ErrDirectRouteRequired) || err.Error() != DirectRouteRequired || handle == nil {
			t.Fatalf("device %s on the relay: handle=%v err=%v", kind, handle, err)
		}
		if err := agent.Deliver(unit); !errors.Is(err, ErrDirectRouteRequired) {
			t.Fatalf("agent %s on the relay: %v", kind, err)
		}
	}
	if err := agent.DeliverWhenDirect(waitingUnits("a")["chat.mirror"]); err != nil {
		t.Fatalf("a held mirror append: %v", err)
	}
	time.Sleep(300 * time.Millisecond)
	if after := ciphertextFrames(b, "device"); after != deviceBefore {
		t.Fatalf("the broker carried %d device CIPHERTEXT frames of waiting kinds", after-deviceBefore)
	}
	if after := ciphertextFrames(b, "agent"); after != agentBefore {
		t.Fatalf("the broker carried %d agent CIPHERTEXT frames of waiting kinds", after-agentBefore)
	}
	if device.Held() != len(RelayWaitingKinds()) || agent.Held() != 1 {
		t.Fatalf("held device=%d agent=%d", device.Held(), agent.Held())
	}
	// a carried kind is carried
	if err := device.Send(context.Background(), []byte(`{"v":1,"kind":"request","id":"m1","route":"message","body":{}}`)); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-received:
		if !strings.Contains(got, `"id":"m1"`) {
			t.Fatalf("answer %q", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a carried request was not answered on the relay")
	}
	if handler.count("request message m1") != 1 || handler.count("") != 1 {
		t.Fatalf("ran %v", handler.ran)
	}
}

// Item 352 check 2: a request of a waiting kind that arrives on the relay — from a phone
// that does not keep the list — is answered with the error word and never runs.
func TestAWaitingRequestOnTheRelayIsAnsweredWithTheErrorWord352(t *testing.T) {
	b := newStandIn(t)
	handler := &recordingHandler{}
	received := make(chan string, 32)
	_, device := linkDirect(t, b, false, false, handler.handle, func(plaintext []byte) { received <- string(plaintext) })
	// an older phone: its client believes it is direct and sends every kind
	decided := make(chan struct{})
	close(decided)
	device.mu.Lock()
	device.directNow = &deviceDirect{decided: decided, pinned: true}
	device.mu.Unlock()
	for kind, unit := range waitingUnits("old") {
		if kind == "part" {
			continue
		}
		if err := device.Send(context.Background(), unit); err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		select {
		case got := <-received:
			want := fmt.Sprintf(`{"v":1,"kind":"response","id":"old-%s","status":409,"body":{"error":"direct_route_required"}}`, kind)
			if strings.HasPrefix(kind, "phone.file.") {
				want = fmt.Sprintf(`{"v":1,"kind":"response","id":"old-%s","status":202,"body":{"message":"waiting for a direct route","state":"waiting_for_direct"}}`, kind)
			}
			if got != want {
				t.Fatalf("%s answered %s", kind, got)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s was not answered", kind)
		}
	}
	if handler.count("request") != 0 {
		t.Fatalf("a waiting request ran on the relay: %v", handler.ran)
	}
}

// Item 352 check 2: on a direct route every kind is sent, both ways, and the broker
// carries none of it.
func TestEveryKindGoesOnADirectRoute352(t *testing.T) {
	b := newStandIn(t)
	handler := &recordingHandler{}
	received := make(chan string, 64)
	agent, device := linkDirect(t, b, true, true, handler.handle, func(plaintext []byte) { received <- string(plaintext) })
	waitRoute(t, agent, device, RouteDirect, 10*time.Second)
	if shown := agent.Status().Route; shown != RouteDirect {
		t.Fatalf("Settings would show %q", shown)
	}
	before := ciphertextFrames(b, "device") + ciphertextFrames(b, "agent")
	for kind, unit := range waitingUnits("d") {
		if err := device.Send(context.Background(), unit); err != nil {
			t.Fatalf("device %s on a direct route: %v", kind, err)
		}
	}
	for kind, unit := range waitingUnits("a") {
		if err := agent.Deliver(unit); err != nil {
			t.Fatalf("agent %s on a direct route: %v", kind, err)
		}
	}
	want := len(RelayWaitingKinds()) + len(RelayWaitingKinds()) - 1 // the agent's units and the device's answers; a part has none
	got := map[string]bool{}
	for deadline := time.After(10 * time.Second); len(got) < want; {
		select {
		case unit := <-received:
			got[unit] = true
		case <-deadline:
			t.Fatalf("received %d of %d units", len(got), want)
		}
	}
	for _, kind := range RelayWaitingKinds() {
		if mark := "request " + kind + " d-" + kind; kind != "part" && handler.count(mark) != 1 {
			t.Fatalf("%s ran %d times", kind, handler.count(mark))
		}
	}
	if handler.count("part ") != 1 {
		t.Fatalf("the part arrived %d times", handler.count("part "))
	}
	if after := ciphertextFrames(b, "device") + ciphertextFrames(b, "agent"); after != before {
		t.Fatalf("the broker carried %d CIPHERTEXT frames on a direct route", after-before)
	}
}

// Item 352 check 4: a transfer that waited on the relay starts by itself when a later
// transport session pins a direct route — after the route had been direct, dropped to
// the relay mid-wait, and come back — and arrives once, on both ends.
func TestAWaitingTransferStartsByItselfWhenADirectRouteReturns352(t *testing.T) {
	b := newStandIn(t)
	handler := &recordingHandler{}
	received := make(chan string, 64)
	agent, device := linkDirect(t, b, true, true, handler.handle, func(plaintext []byte) { received <- string(plaintext) })
	waitRoute(t, agent, device, RouteDirect, 10*time.Second)
	reconnect := func() {
		t.Helper()
		device.Close()
		for deadline := time.Now().Add(10 * time.Second); agent.Status().State != "holding"; time.Sleep(20 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("the agent did not return to holding: %+v", agent.Status())
			}
		}
		ready := make(chan struct{}, 4)
		if err := device.Connect(context.Background(), Dial(b.address), func(plaintext []byte) { received <- string(plaintext) }, func(line string) {
			if strings.HasPrefix(line, "session ") {
				ready <- struct{}{}
			}
		}); err != nil {
			t.Fatal(err)
		}
		select {
		case <-ready:
		case <-time.After(10 * time.Second):
			t.Fatal("no session after reconnecting")
		}
	}
	// the route drops to the relay: the next transport session's setup loses the device's
	// answer and falls back (§ 7)
	b.mu.Lock()
	b.lose = map[string]bool{"device 0x51": true}
	b.deadline = 30 * time.Second
	b.mu.Unlock()
	reconnect()
	for deadline := time.Now().Add(10 * time.Second); b.count("agent 0x53", b.frames) == 0 || agent.Status().State != "phone connected"; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the second setup did not fall back: agent=%+v", agent.Status())
		}
	}
	if device.Route() != RouteRelay || agent.Route() != RouteRelay {
		t.Fatalf("route agent=%s device=%s", agent.Route(), device.Route())
	}
	upload := waitingUnits("wait")["chat.attachment.upload"]
	handle, err := device.SendWithHandle(context.Background(), upload)
	if !errors.Is(err, ErrDirectRouteRequired) || handle == nil {
		t.Fatalf("the upload on the relay: handle=%v err=%v", handle, err)
	}
	mirror := waitingUnits("wait")["chat.mirror"]
	if err := agent.DeliverWhenDirect(mirror); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	if handler.count("wait-") != 0 || device.Held() != 1 || agent.Held() != 1 {
		t.Fatalf("on the relay: ran=%v held device=%d agent=%d", handler.ran, device.Held(), agent.Held())
	}
	// the route comes back: nobody asks again
	b.mu.Lock()
	b.lose = nil
	b.mu.Unlock()
	reconnect()
	waitRoute(t, agent, device, RouteDirect, 10*time.Second)
	select {
	case <-handle.Done():
		if handle.Outcome() != "delivered" {
			t.Fatalf("the upload ended %q", handle.Outcome())
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("the held upload never went: ran=%v held=%d", handler.ran, device.Held())
	}
	sawMirror := 0
	for deadline := time.After(5 * time.Second); sawMirror == 0; {
		select {
		case unit := <-received:
			if unit == string(mirror) {
				sawMirror++
			}
		case <-deadline:
			t.Fatalf("the held mirror append never arrived; agent held=%d", agent.Held())
		}
	}
	select {
	case unit := <-received:
		if unit == string(mirror) {
			t.Fatal("the mirror append arrived twice")
		}
	case <-time.After(300 * time.Millisecond):
	}
	if handler.count("request chat.attachment.upload wait-") != 1 || device.Held() != 0 || agent.Held() != 0 {
		t.Fatalf("after the direct route: ran=%v held device=%d agent=%d", handler.ran, device.Held(), agent.Held())
	}
}

// Item 352: the held list is bounded; past it nothing is kept and the error still says
// direct_route_required.
func TestTheHeldListIsBounded352(t *testing.T) {
	var held heldList
	unit := heldUnit{plaintext: make([]byte, maxHeldBytes/maxHeldUnits)}
	for range maxHeldUnits {
		if !held.add(unit) {
			t.Fatal("the bound came early")
		}
	}
	if held.add(heldUnit{plaintext: []byte("x")}) || !errors.Is(errHeldFull, ErrDirectRouteRequired) {
		t.Fatal("the held list grew past its bound")
	}
	if held.bytes != maxHeldBytes {
		t.Fatalf("bytes %d", held.bytes)
	}
}

// Item 352: the shared list is the contract's, exactly, and only those kinds wait.
func TestTheWaitingKindsAreTheContracts352(t *testing.T) {
	for _, kind := range RelayWaitingKinds() {
		if !WaitsForDirect(waitingUnits("k")[kind]) {
			t.Fatalf("%s does not wait", kind)
		}
	}
	for _, route := range []string{"message", "stop", "approve", "state", "resync", "chat.open", "chat.history", "chat.list.page", "chat.create", "chat.rename", "chat.delete", "chat.close", "chat.reopen", "chat.archive", "chat.unarchive", "chat.archived", "chat.search", "tool", "model.start", "model.stop"} {
		if WaitsForDirect([]byte(fmt.Sprintf(`{"v":1,"kind":"request","id":"x","route":"%s","body":{}}`, route))) {
			t.Fatalf("%s waits", route)
		}
	}
	for _, kind := range []string{"snapshot", "patch", "event", "response", "direct.hello"} {
		if WaitsForDirect([]byte(fmt.Sprintf(`{"v":1,"kind":"%s","id":"chat.file"}`, kind))) {
			t.Fatalf("%s waits", kind)
		}
	}
}

// Item 352: the shared client's list and its local answer are the contract's vectors.
func TestTheSharedClientFollowsTheRelayVectors352(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "docs", "direct-transport-v1-vectors.json"))
	if err != nil {
		t.Fatal(err)
	}
	var vectors struct {
		RelayKinds struct {
			Waits         []string `json:"waits"`
			ErrorWord     string   `json:"error_word"`
			RouteWords    []string `json:"route_words"`
			RefusedAnswer struct {
				Request json.RawMessage `json:"request"`
				Answer  json.RawMessage `json:"answer"`
			} `json:"refused_answer"`
		} `json:"relay_kinds"`
	}
	if err := json.Unmarshal(raw, &vectors); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(vectors.RelayKinds.Waits, RelayWaitingKinds()) || vectors.RelayKinds.ErrorWord != DirectRouteRequired ||
		!slices.Equal(vectors.RelayKinds.RouteWords, []string{RouteDirect, RouteRelay}) {
		t.Fatalf("the vectors say %+v", vectors.RelayKinds)
	}
	answer, ok := directRouteRequiredAnswer(vectors.RelayKinds.RefusedAnswer.Request)
	var got, want any
	_ = json.Unmarshal(answer, &got)
	_ = json.Unmarshal(vectors.RelayKinds.RefusedAnswer.Answer, &want)
	if !ok || !reflect.DeepEqual(got, want) {
		t.Fatalf("answered %s, the vector says %s", answer, vectors.RelayKinds.RefusedAnswer.Answer)
	}
}
