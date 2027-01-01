package web

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"harness/internal/agent"
	"harness/internal/broker"
	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/hostplatform"
	"harness/internal/tools"
)

func TestPocketPlanRefusesOnlyPocketTools3d9(t *testing.T) {
	f := newPhoneAccessFixture(t)
	client := &BrokerClient{}
	client.lan.plan = broker.PlanToken{Plan: "free", Expires: time.Now().Add(time.Hour)}
	f.stream.pocketPaid = client.pocketPaidPlan
	for _, route := range []string{"capture.list", "capture.send", "capture.remove", "capture.flows", "capture.status", "capture.routes", "capture.batch.deliver", "capture.batch.status", "phone.folder.list", "phone.file.pull", "phone.file.send", "task.list", "task.save", "task.remove", "task.run", "place.event", "clipboard.get", "clipboard.set", "screen.look", "network.answer"} {
		if result := f.request(route, map[string]any{}, 403); result["error"] != "needs_pro" {
			t.Fatalf("%s: %v", route, result)
		}
	}
	if result := f.request("chat.attachment.upload", map[string]any{"capture_id": "fixture"}, 403); result["error"] != "needs_pro" {
		t.Fatal(result)
	}
	// These shared chat operations proceed to their ordinary validation.
	f.request("chat.attachment.upload", map[string]any{}, 400)
	f.request("chat.attachment.upload", map[string]any{"capture_id": "fixture", "photo_request": "fixture"}, 400)
	f.request("pocket.state", map[string]any{}, 200)
	created := f.request("chat.create", map[string]any{}, 201)
	chat := created["session"].(map[string]any)["id"].(string)
	f.request("chat.attachment.upload", map[string]any{"session_id": chat, "name": "note.txt", "content": "Zml4dHVyZQ"}, 200)
	client.lan.plan.Plan = "paid"
	f.requestID("repeat", "task.list", map[string]any{}, 200)
	client.lan.plan.Plan = "free"
	if result := f.requestID("repeat", "task.list", map[string]any{}, 403); result["error"] != "needs_pro" {
		t.Fatal(result)
	}
	client.lan.plan.Plan = "paid"
	client.lan.plan.Expires = time.Now().Add(-time.Hour)
	f.request("task.list", map[string]any{}, 403)
}

func TestPocketTasksAndDesktop3d9(t *testing.T) {
	f := newPhoneAccessFixture(t)
	s := f.server
	var clipboard string
	var captured int
	s.pocketDesktopOps = &pocketDesktopOps{
		clipboardAvailable: func() bool { return true }, screenAvailable: func() bool { return true },
		readClipboard: func() (hostplatform.PocketClipboard, error) {
			return hostplatform.PocketClipboard{Kind: "text", Text: clipboard}, nil
		},
		writeClipboard: func(text string) error { clipboard = text; return nil },
		readScreen: func(display int) (hostplatform.PocketScreen, error) {
			captured = display
			return hostplatform.PocketScreen{Display: display, Width: 1, Height: 1, Content: "fixture"}, nil
		},
	}
	state := f.request("pocket.state", map[string]any{}, 200)
	if state["clipboard"] != true || state["look"] != true || state["look_version"] != float64(2) {
		t.Fatal(state)
	}
	f.request("clipboard.set", map[string]any{"text": "fixture"}, 200)
	if got := f.request("clipboard.get", map[string]any{}, 200)["text"]; got != "fixture" {
		t.Fatal(got)
	}
	f.request("screen.look", map[string]any{"display": 2}, 200)
	if captured != 2 {
		t.Fatal(captured)
	}
	s.phone.Access.SetPeer("another-phone")
	f.request("clipboard.get", map[string]any{}, 403)
	f.request("screen.look", map[string]any{}, 403)
	s.phone.Access.SetPeer("fixture-phone")
	newTask := map[string]any{"name": "Task", "agent_id": s.ConfigSnapshot().DefaultAgentID(), "text": "Say ready"}
	task := f.request("task.save", newTask, 201)
	id := task["id"].(string)
	if !pocketID(id) || task["version"] != float64(1) {
		t.Fatal(task)
	}
	if tasks := f.request("task.list", map[string]any{}, 200)["tasks"].([]any); len(tasks) != 1 {
		t.Fatal(tasks)
	}
	newTask["id"], newTask["version"] = id, 1
	newTask["name"] = "Edited"
	f.request("task.save", newTask, 200)
	f.request("task.save", newTask, 409)
	f.request("place.event", map[string]any{"event_id": "0123456789abcdef0123456789abcdef", "event": "arrived", "place": "Home", "task_id": id, "at": time.Now(), "latitude": 1}, 400)
	f.request("task.remove", map[string]any{"id": id}, 200)
	f.request("task.remove", map[string]any{"id": id}, 200)
}

func TestPocketScreenRecordingRefusalSaysSo3m9(t *testing.T) {
	f := newPhoneAccessFixture(t)
	s := f.server
	s.pocketDesktopOps = &pocketDesktopOps{
		clipboardAvailable: func() bool { return true }, screenAvailable: func() bool { return true },
		readClipboard:  func() (hostplatform.PocketClipboard, error) { return hostplatform.PocketClipboard{}, nil },
		writeClipboard: func(string) error { return nil },
		readScreen: func(display int) (hostplatform.PocketScreen, error) {
			return hostplatform.PocketScreen{}, fmt.Errorf("recording_refused")
		},
	}
	result := f.request("screen.look", map[string]any{}, 409)
	if result["error"] != "recording_refused" {
		t.Fatal(result)
	}
}

func TestPocketNativePNGParts(t *testing.T) {
	f := newPhoneAccessFixture(t)
	screens := []hostplatform.PocketDisplay{{Display: 1, Width: 1920, Height: 1080, Scale: 1, Primary: true}, {Display: 2, Width: 2560, Height: 1440, Scale: 1.25}}
	img := image.NewRGBA(image.Rect(0, 0, 2560, 1440))
	rng := rand.New(rand.NewPCG(45, 33))
	for i := 0; i < len(img.Pix); i += 4 {
		n := rng.Uint32()
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = byte(n), byte(n>>8), byte(n>>16), 255
	}
	var data bytes.Buffer
	if err := png.Encode(&data, img); err != nil {
		t.Fatal(err)
	}
	captures := 0
	f.server.pocketDesktopOps = &pocketDesktopOps{screenAvailable: func() bool { return true }, readScreen: func(index int) (hostplatform.PocketScreen, error) {
		if index == 0 {
			return hostplatform.PocketScreen{Screens: screens}, nil
		}
		if index == 1 {
			return hostplatform.PocketScreen{}, fmt.Errorf("screen_locked")
		}
		if index != 2 {
			return hostplatform.PocketScreen{}, fmt.Errorf("invalid_body")
		}
		captures++
		return hostplatform.PocketScreen{Screens: screens, MIME: "image/png", Display: index, Displays: 2, Width: 2560, Height: 1440, Content: base64.RawURLEncoding.EncodeToString(data.Bytes())}, nil
	}}
	list := f.request("screen.look", map[string]any{"list": true}, 200)
	if captures != 0 || list["content"] != nil || list["screens"].([]any)[1].(map[string]any)["scale"] != 1.25 {
		t.Fatal("list", list)
	}
	f.request("screen.look", map[string]any{"list": true, "display": 2}, 400)
	f.request("screen.look", map[string]any{"display": 3}, 400)
	if f.request("screen.look", map[string]any{}, 409)["error"] != "screen_locked" {
		t.Fatal("primary")
	}
	unit := f.server.dispatchAppMessage("fixture-phone", []byte(`{"v":1,"kind":"request","id":"png","route":"screen.look","body":{"display":2}}`), f.stream)
	var parts [][]byte
	sink := deviceSinkFunc(func(raw []byte) error {
		if len(raw) > appWireMax {
			t.Fatal("oversize part")
		}
		parts = append(parts, raw)
		return nil
	})
	if deliverPhoneAnswer(sink, f.server, "png", unit, f.stream) != nil || len(parts) < 2 || captures != 1 {
		t.Fatal("not tiled")
	}
	joined, err := appReassemble(parts)
	if err != nil || !bytes.Equal(joined, unit) {
		t.Fatal("reassembly", err)
	}
	var response struct{ Body hostplatform.PocketScreen }
	if json.Unmarshal(joined, &response) != nil {
		t.Fatal("response")
	}
	shot := response.Body
	got, err := base64.RawURLEncoding.DecodeString(shot.Content)
	if err != nil || !bytes.Equal(got, data.Bytes()) || shot.MIME != "image/png" || shot.Width != 2560 || shot.Height != 1440 || shot.Display != 2 {
		t.Fatal("image")
	}
	t.Logf("2560x1440 synthetic PNG %d bytes, unit %d bytes, %d parts", len(got), len(unit), len(parts))
}

func TestPocketPlaceReceiptBound3d9(t *testing.T) {
	server := &Server{roots: RuntimeRoots{Data: t.TempDir()}}
	folder := server.pocketFolder("places")
	if err := server.loadPocketReceipts(); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	for index := 0; index < 1001; index++ {
		name := fmt.Sprintf("%032x.json", index)
		if err := pocketWrite(filepath.Join(folder, name), pocketReceipt{SessionID: "s1", RunID: "r1", Completed: true}); err != nil {
			t.Fatal(err)
		}
		server.pocketReceiptOrder = append(server.pocketReceiptOrder, name)
		if err := server.prunePocketReceipts(); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := pocketRecords(folder)
	if err != nil || len(entries) != 1000 {
		t.Fatalf("receipts=%d: %v", len(entries), err)
	}
	if entries[0].Name() == fmt.Sprintf("%032x.json", 0) {
		t.Fatal("oldest receipt retained")
	}
	restarted := &Server{roots: server.roots}
	if err := restarted.loadPocketReceipts(); err != nil || len(restarted.pocketReceiptOrder) != 1000 {
		t.Fatalf("restart receipt count %d: %v", len(restarted.pocketReceiptOrder), err)
	}
	t.Logf("1001 place receipts and restart in %s", time.Since(start))
}

func TestPocketApprovalConfirmation3d9(t *testing.T) {
	s, registry, writers, _, _, _ := consoleServer(t)
	defer writers.Close()
	s.cfg.Approval.ConfirmOnPhone = true
	client := &BrokerClient{}
	client.lan.plan = broker.PlanToken{Plan: "free", Expires: time.Now().Add(time.Hour)}
	s.broker = client
	chat, err := registry.Create("Confirmation", s.ConfigSnapshot().DefaultAgentID(), "")
	if err != nil {
		t.Fatal(err)
	}
	runner := agent.NewRunner(s.bus, tools.New(), nil, s.Connection, func() config.Config { return s.ConfigSnapshot() })
	s.SetRuntime(nil, runner, nil)
	cards, unsubscribe := s.bus.Subscribe()
	defer unsubscribe()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	result := make(chan string, 1)
	go func() {
		decision, err := runner.Gate().WaitPolicyDecision(ctx, chat, "r1", "call", "write_file", map[string]any{"path": "fixture.txt"})
		if err != nil {
			decision = err.Error()
		}
		result <- decision
	}()
	for {
		select {
		case event := <-cards:
			if event.Type != events.ApprovalRequired {
				continue
			}
			if event.Data.(map[string]any)["confirm"] != true {
				t.Fatal(event.Data)
			}
			body := fmt.Sprintf(`{"session_id":%q,"call_id":"call","decision":"approve"}`, chat.ID)
			first := dispatch(t, s, fmt.Sprintf(`{"v":1,"kind":"request","id":"first","route":"approve","body":%s}`, body))
			if first.Status != 409 {
				t.Fatal(first.Status, string(first.Body))
			}
			second := dispatch(t, s, fmt.Sprintf(`{"v":1,"kind":"request","id":"second","route":"approve","body":{"session_id":%q,"call_id":"call","decision":"approve","confirmed":true}}`, chat.ID))
			if second.Status != 200 {
				t.Fatal(second.Status, string(second.Body))
			}
			if got := <-result; got != "once" {
				t.Fatal(got)
			}
			return
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}

func TestPocketRunPlaceAndNetwork3d9(t *testing.T) {
	var network atomic.Bool
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if network.CompareAndSwap(true, false) {
			fixtureCaptureTool(w, "network-call", "ask_network", map[string]string{"question": "Which network?"})
			return
		}
		writeModelDone(w)
	}))
	defer model.Close()
	f := newAgentConnectionFixture(t, model.URL, model.URL)
	s := f.server
	s.phone.Access.SetPeer("fixture-phone")
	reg := tools.New(tools.AskNetwork{})
	reg.Configure(s.ConfigSnapshot())
	runner := agent.NewRunner(s.bus, reg, s.prompt, s.Connection, s.ConfigSnapshot)
	s.SetRuntime(agent.NewScheduler(runner, f.registry, s.bus, s.ConfigSnapshot), runner, s.prompt)
	runner.SetPhotoPairing(func() string { return "fixture-phone" })
	phone := &phoneAccessFixture{t: t, server: s, stream: newPhoneStreamState()}
	stream, unsubscribe := s.bus.Subscribe()
	defer unsubscribe()
	task := phone.request("task.save", map[string]any{"name": "READY", "agent_id": s.ConfigSnapshot().DefaultAgentID(), "text": "Say READY"}, 201)
	id := task["id"]
	waitRun := func(chatID string) {
		t.Helper()
		timer := time.NewTimer(12 * time.Second)
		defer timer.Stop()
		for {
			select {
			case event := <-stream:
				if event.Type == events.RunStopped && event.SessionID == chatID {
					return
				}
			case <-timer.C:
				t.Fatal("run did not finish", chatID)
			}
		}
	}
	run := phone.request("task.run", map[string]any{"id": id}, 202)
	waitRun(run["session_id"].(string))
	place := map[string]any{"event_id": "0123456789abcdef0123456789abcdef", "event": "arrived", "place": "Home", "task_id": id, "at": time.Now()}
	first := phone.request("place.event", place, 202)
	waitRun(first["session_id"].(string))
	again := phone.request("place.event", place, 200)
	if first["session_id"] != again["session_id"] || first["run_id"] != again["run_id"] {
		t.Fatal(first, again)
	}
	chat, _ := f.registry.Get(first["session_id"].(string))
	found := false
	for _, msg := range chat.MessagesCopy() {
		if msg.Role == "user" && msg.PlaceLabel == "Arrived at Home" && msg.Content == "Say READY" {
			found = true
		}
	}
	if !found {
		t.Fatal("place display metadata missing")
	}
	network.Store(true)
	started := phone.request("task.run", map[string]any{"id": id}, 202)
	timer := time.NewTimer(12 * time.Second)
	defer timer.Stop()
	for {
		select {
		case event := <-stream:
			if event.Type != agent.NetworkRequested {
				continue
			}
			request := event.Data.(agent.NetworkRequest)
			body := map[string]any{"session_id": request.SessionID, "call_id": request.CallID, "answer": "sent", "text": "Wi-Fi: fixture"}
			phone.request("network.answer", body, 200)
			waitRun(started["session_id"].(string))
			chat, _ := f.registry.Get(started["session_id"].(string))
			if !chat.ExternalContentSeen() {
				t.Fatal("network result not marked outside")
			}
			return
		case <-timer.C:
			t.Fatal("network request did not arrive")
		}
	}
}
