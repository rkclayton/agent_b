package web

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"harness/internal/agent"
	"harness/internal/capture"
	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/phoneaccess"
	"harness/internal/projection"
	"harness/internal/tools"
)

func TestPhonePhotoDirectReconnectDeclineQueueAndStop(t *testing.T) {
	for _, mode := range []string{"attach", "decline", "queued", "stop", "unlinked"} {
		t.Run(mode, func(t *testing.T) {
			before := make(chan string, 10)
			var turns atomic.Int32
			model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				var body struct {
					Stream bool `json:"stream"`
				}
				_ = json.Unmarshal(raw, &body)
				if !body.Stream {
					fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"Fixture title"},"finish_reason":"stop"}]}`)
					return
				}
				before <- string(raw)
				n := turns.Add(1)
				w.Header().Set("Content-Type", "text/event-stream")
				if n == 1 {
					fixtureCaptureTool(w, "fixture-photo-call", "ask_photo", map[string]string{"question": "Photograph the fixture label."})
					return
				}
				if mode == "attach" && n == 2 {
					path := regexp.MustCompile(`attachments/capture-[0-9a-f-]+\.capture\.json`).FindString(string(raw))
					fixtureCaptureTool(w, "fixture-read", "read_file", map[string]string{"path": path})
					return
				}
				fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"The fixture check finished.\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
			}))
			defer model.Close()
			f := newAgentConnectionFixture(t, model.URL, model.URL)
			s := f.server
			s.bus.SetSink(nil)
			s.SetProjection(projection.NewStore(), f.writers)
			s.bus.SetDurableSink(f.writers.WriteRecord, s.projector.Apply, s.projector.MarkStale)
			if _, err := s.projector.Snapshot(f.writers.SessionCursors()); err != nil {
				t.Fatal(err)
			}
			cfg := s.ConfigSnapshot()
			cfg.Approval.Mode = config.ApprovalModeMutating
			reg := tools.New(tools.NewAskPhoto(), tools.NewReadFile(cfg.Tools.ReadFile))
			reg.Configure(cfg)
			runner := agent.NewRunner(s.bus, reg, s.prompt, s.Connection, func() config.Config { return cfg })
			s.SetRuntime(agent.NewScheduler(runner, f.registry, s.bus, func() config.Config { return cfg }), runner, s.prompt)
			owner := "fixture-pairing"
			runner.SetPhotoPairing(func() string {
				if mode == "unlinked" {
					return ""
				}
				return owner
			})
			connect := func() (*recordingDevice, *phoneStreamState, func()) {
				device, live := &recordingDevice{}, newPhoneStreamState()
				live.device = owner
				ctx, cancel := context.WithCancel(t.Context())
				done := make(chan struct{})
				go func() {
					defer close(done)
					s.streamUnitsToDeviceOpening(ctx, device, nil, live)
				}()
				device.waitFor(t, "phone list", func(unit map[string]any) bool {
					event, _ := unit["data"].(map[string]any)
					return event["type"] == events.ChatListSnapshot
				})
				return device, live, func() { cancel(); <-done }
			}
			device, live, disconnect := connect()
			defer disconnect()
			id := f.session.ID
			sequence := 0
			send := func(pairing, route string, body any, want int) appResponseUnit {
				t.Helper()
				sequence++
				raw, _ := json.Marshal(body)
				response := s.dispatchAppMessage(pairing, []byte(fmt.Sprintf(`{"v":1,"kind":"request","id":"photo-%d","route":%q,"body":%s}`, sequence, route, raw)), live)
				var answer appResponseUnit
				if err := json.Unmarshal(response, &answer); err != nil || answer.Status != want {
					t.Fatalf("%s returned %s, want %d: %v", route, response, want, err)
				}
				return answer
			}
			modelRequest := func() string {
				t.Helper()
				select {
				case request := <-before:
					return request
				case <-time.After(15 * time.Second):
					t.Fatal("no model request")
					return ""
				}
			}
			send(owner, "message", map[string]string{"session_id": id, "text": "Read the fixture label."}, 202)
			outbound := modelRequest()
			if !strings.Contains(outbound, `"name":"ask_photo"`) {
				t.Fatal("photo tool was removed from the configured request")
			}
			if mode == "unlinked" {
				if got := modelRequest(); !strings.Contains(got, "No phone linked.") {
					t.Fatal("missing no-phone result")
				}
				return
			}
			photoEvent := func(device *recordingDevice, kind string) map[string]any {
				t.Helper()
				unit := device.waitFor(t, kind, func(unit map[string]any) bool {
					event, _ := unit["data"].(map[string]any)
					return event["type"] == kind
				})
				return unit["data"].(map[string]any)["data"].(map[string]any)
			}
			request := photoEvent(device, agent.PhotoRequested)
			callID, _ := request["call_id"].(string)
			if !phoneaccess.ValidPhotoID(callID) || request["chat_name"] != "main" || request["pc_name"] == "" ||
				request["question"] != "Photograph the fixture label." || request["session_id"] != id {
				t.Fatal("incomplete or incorrect photo card")
			}
			body := map[string]string{"session_id": id, "call_id": callID, "answer": "declined"}
			send("different-fixture-pairing", "photo.answer", body, 404)
			switch mode {
			case "attach":
				disconnect()
				var secondDone func()
				device, live, secondDone = connect()
				defer secondDone()
				if rejoined := photoEvent(device, agent.PhotoRequested); rejoined["call_id"] != callID {
					t.Fatal("reconnect replaced the live request")
				}
				upload := photoFixture(t, id, callID)
				send(owner, "chat.attachment.upload", upload, 200)
				send(owner, "chat.attachment.upload", upload, 200)
				if got := modelRequest(); !strings.Contains(got, "Photo attached.") ||
					!strings.Contains(got, "untrusted:true") || strings.Contains(got, "fixture OCR marker") {
					t.Fatal("answer did not attach the photo through the ordinary model path")
				}
				if got := modelRequest(); !strings.Contains(got, "fixture OCR marker") ||
					!strings.Contains(got, "BEGIN UNTRUSTED ATTACHMENT EXTRACTION") {
					t.Fatal("photo OCR reached the model without its frame")
				}
				messages := f.session.MessagesCopy()
				count := 0
				for _, message := range messages {
					if message.Role == "user" && len(message.Attachments) == 4 {
						count++
					}
				}
				if count != 1 {
					t.Fatalf("two-page capture was attached %d times", count)
				}
			case "decline":
				send(owner, "photo.answer", body, 200)
				if got := modelRequest(); !strings.Contains(got, "Photo declined.") {
					t.Fatal("declined photo did not continue the run")
				}
			case "queued":
				body["answer"] = "queued"
				send(owner, "photo.answer", body, 200)
				if got := modelRequest(); !strings.Contains(got, "Photo is on its way.") {
					t.Fatal("relay queue was described as a failure or a delivered photo")
				}
				send(owner, "chat.attachment.upload", photoFixture(t, id, callID), 200)
				if got := modelRequest(); !strings.Contains(got, "Photo received from the phone.") {
					t.Fatal("later direct upload did not attach in the same chat")
				}
			case "stop":
				send(owner, "stop", map[string]string{"session_id": id}, 200)
				send(owner, "photo.answer", body, 404)
			}
			if closed := photoEvent(device, agent.PhotoClosed); closed["call_id"] != callID {
				t.Fatal("wrong card closed")
			}
		})
	}
}

func photoFixture(t *testing.T, chat, call string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "docs", "capture-v1-vectors.json"))
	if err != nil {
		t.Fatal(err)
	}
	var vectors []struct {
		Capture json.RawMessage
		Files   map[string]string
	}
	if err := json.Unmarshal(data, &vectors); err != nil || len(vectors) == 0 {
		t.Fatal("capture fixture unavailable")
	}
	record, err := capture.Decode(vectors[0].Capture)
	if err != nil || len(record.Images) == 0 {
		t.Fatal("capture fixture has no picture")
	}
	first := record.Images[0]
	image, err := base64.StdEncoding.DecodeString(vectors[0].Files[first.Name])
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(image)
	second := capture.Image{Name: "second.png", Bytes: int64(len(image)), SHA256: fmt.Sprintf("%x", sum), MediaType: first.MediaType}
	record.ID = capture.NewID()
	record.Text = "fixture OCR marker"
	record.Images = []capture.Image{first, second}
	record.Pages = []capture.Page{{Text: "First page", Image: first.Name}, {Text: "Second page", Image: second.Name}}
	raw, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	var frame bytes.Buffer
	if err := binary.Write(&frame, binary.BigEndian, uint32(len(raw))); err != nil {
		t.Fatal(err)
	}
	frame.Write(raw)
	frame.Write(image)
	frame.Write(image)
	return map[string]any{"session_id": chat, "photo_request": call, "capture_id": record.ID, "content": base64.RawURLEncoding.EncodeToString(frame.Bytes())}
}
