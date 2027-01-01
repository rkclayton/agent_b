package web

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"harness/internal/agent"
	"harness/internal/broker"
	"harness/internal/config"
	"harness/internal/delivery"
	"harness/internal/events"
	"harness/internal/projection"
	"harness/internal/session"
	"harness/internal/testdelivery"
	"harness/internal/tools"
)

func TestPhoneImageOutputSurvivesReopenAndUsesDirectChunks37d(t *testing.T) {
	encode := func(width, height int) []byte {
		var file bytes.Buffer
		if err := (&png.Encoder{CompressionLevel: png.NoCompression}).Encode(&file, image.NewRGBA(image.Rect(0, 0, width, height))); err != nil {
			t.Fatal(err)
		}
		return file.Bytes()
	}
	originals := [][]byte{encode(1400, 1100), encode(18, 40)}
	if len(originals[0]) <= phoneFileLimit {
		t.Fatal("oversize fixture is too small")
	}
	for _, exchange := range []bool{false, true} {
		t.Run(fmt.Sprintf("exchange=%t", exchange), func(t *testing.T) {
			server, registry, writers, _, cfg, root := consoleServer(t)
			defer writers.Close()
			server.bus.SetSink(nil)
			server.bus.SetDurableSink(writers.WriteRecord, server.projector.Apply, server.projector.MarkStale)
			cfg.Telemetry.Enabled = false
			cfg.Context.Accounting = "estimated"
			if exchange {
				cfg.Deliver.Mode, cfg.Deliver.ExchangeFolder = config.DeliverModeBoth, filepath.Join(root, "exchange")
			}
			model, pictureCalls := phoneImageModel(t, originals)
			defer model.Close()
			cfg.Connections[0].BaseURL, cfg.Connections[0].Capabilities.Images = model.URL, true
			imageTool := tools.NewImage()
			imageTool.Configure(*cfg)
			promptFile := filepath.Join(root, "prompt.md")
			if err := os.WriteFile(promptFile, []byte("fixture {{workspace}}"), 0o600); err != nil {
				t.Fatal(err)
			}
			prompt, err := agent.LoadTemplate(promptFile)
			if err != nil {
				t.Fatal(err)
			}
			runner := agent.NewRunner(server.bus, tools.New(imageTool), prompt, server.Connection, server.ConfigSnapshot)
			manager := delivery.New(server.bus, testdelivery.Guard(t, server.ConfigSnapshot))
			runner.SetDeliverer(func(chat *session.Session, run string, sources []delivery.Source) delivery.Result {
				return manager.Deliver(chat, run, sources)
			})
			server.SetRuntime(agent.NewScheduler(runner, registry, server.bus, server.ConfigSnapshot), runner, prompt)
			chat, err := registry.Create("fixture", "coder", "")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := server.projector.Snapshot(writers.SessionCursors()); err != nil {
				t.Fatal(err)
			}
			live, unsubscribe := server.bus.Subscribe()
			defer unsubscribe()
			const pairing = "paired-fixture"
			send := generatedAppRequests(t, server)
			submit := send(pairing, "message", map[string]any{"session_id": chat.ID, "text": "Create two pictures."}, 202)
			var receipt struct {
				RunID string `json:"run_id"`
			}
			if err := json.Unmarshal(submit.Body, &receipt); err != nil || receipt.RunID == "" {
				t.Fatalf("no run receipt: %s", submit.Body)
			}
			generated := waitGeneratedImageRun(t, live, receipt.RunID)
			if generated.Capability != broker.GeneratedImageCapability || len(generated.Images) != 2 || pictureCalls.Load() != 1 {
				t.Fatalf("generation receipt=%+v, provider calls=%d", generated, pictureCalls.Load())
			}
			for index, picture := range generated.Images {
				if int64(len(originals[index])) != picture.Bytes || fmt.Sprintf("%x", sha256.Sum256(originals[index])) != picture.SHA256 {
					t.Fatalf("wrong order or revision: %+v", generated.Images)
				}
			}
			restored := projection.NewStore()
			server.SetProjection(restored, writers)
			reopened := send(pairing, "chat.open", map[string]any{"session_id": chat.ID}, 200)
			if !bytes.Contains(reopened.Body, []byte(generated.Images[0].ID)) || !bytes.Contains(reopened.Body, []byte(events.ImagesGenerated)) ||
				bytes.Contains(reopened.Body, []byte(pairing)) {
				t.Fatal("reopened chat lost its output or exposed its pairing binding")
			}
			request := broker.GeneratedImageRequest{
				SessionID: chat.ID, RunID: receipt.RunID, OutputID: generated.Images[0].ID, Variant: "preview",
			}
			send(pairing, "chat.file", map[string]any{
				"session_id": chat.ID, "run_id": request.RunID, "item": 0, "output_id": request.OutputID, "variant": "preview",
			}, 400)
			send("new-pairing", "chat.file", request, 404)
			other, otherRegistry, otherWriters, _, _, _ := consoleServer(t)
			defer otherWriters.Close()
			otherChat, err := otherRegistry.Create("fixture", "coder", "")
			if err != nil || otherChat.ID != chat.ID {
				t.Fatal("independent PC fixture failed to reuse the chat ID")
			}
			generatedAppRequests(t, other)(pairing, "chat.file", request, 404)
			preview := decodeGeneratedImageFile(t, send(pairing, "chat.file", request, 200))
			shape, err := png.DecodeConfig(bytes.NewReader(preview.data))
			if err != nil || max(shape.Height, shape.Width) > 640 || preview.mime != "image/png" || len(preview.data) > generatedPreviewBytes {
				t.Fatalf("bad bounded preview %v %s %d bytes: %v", shape, preview.mime, len(preview.data), err)
			}
			request.Variant = "original"
			send(pairing, "chat.file", request, 413)
			var offset int64
			request.Offset = &offset
			first := decodeGeneratedImageFile(t, send(pairing, "chat.file", request, 200))
			offset = first.next
			send("new-pairing", "chat.file", request, 409)
			server.phone.Download.Mu.Lock()
			server.phone.Download.Clear()
			server.phone.Download.Mu.Unlock()
			send(pairing, "chat.file", request, 409)
			var original bytes.Buffer
			for offset = 0; offset < generated.Images[0].Bytes; {
				part := decodeGeneratedImageFile(t, send(pairing, "chat.file", request, 200))
				if part.next <= offset || part.digest != generated.Images[0].SHA256 || part.mime != "image/png" {
					t.Fatalf("bad part offset %d, next %d", offset, part.next)
				}
				original.Write(part.data)
				offset = part.next
			}
			if !bytes.Equal(original.Bytes(), originals[0]) || pictureCalls.Load() != 1 {
				t.Fatal("the download changed the original or ran the provider again")
			}
			request.Offset, request.OutputID = nil, generated.Images[1].ID
			second := decodeGeneratedImageFile(t, send(pairing, "chat.file", request, 200))
			if !bytes.Equal(second.data, originals[1]) {
				t.Fatal("the second image changed bytes")
			}
			unit, _ := json.Marshal(request)
			if !broker.WaitsForDirect([]byte(fmt.Sprintf(`{"v":1,"kind":"request","id":"relay-check","route":"chat.file","body":%s}`, unit))) {
				t.Fatal("generated image request would use the relay")
			}
			changed := append([]byte(nil), originals[1]...)
			changed[len(changed)-1] ^= 1
			if err := os.WriteFile(filepath.Join(chat.Workspace, generated.Images[1].Name), changed, 0o600); err != nil {
				t.Fatal(err)
			}
			send(pairing, "chat.file", request, 404)
			if err := os.Remove(filepath.Join(chat.Workspace, generated.Images[1].Name)); err != nil {
				t.Fatal(err)
			}
			send(pairing, "chat.file", request, 404)
		})
	}
}

func TestGeneratedIllustrationPreviewLeavesOriginalUntouched37d(t *testing.T) {
	original := []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="960" height="640" viewBox="0 0 960 640"><rect width="960" height="640" fill="none"/></svg>`)
	preview, mime := generatedImagePreview(original, broker.GeneratedImage{MIME: "image/svg+xml", Width: 960, Height: 640})
	if mime != "image/svg+xml" || !bytes.Contains(preview, []byte(`width="640" height="427" viewBox="0 0 960 640"`)) ||
		!bytes.Contains(original, []byte(`width="960" height="640" viewBox="0 0 960 640"`)) {
		t.Fatalf("preview changed original or drawing geometry: %q", preview)
	}
}

func phoneImageModel(t *testing.T, originals [][]byte) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var pictureCalls atomic.Int32
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/chat/completions":
			body, _ := io.ReadAll(r.Body)
			w.Header().Set("Content-Type", "text/event-stream")
			if strings.Contains(string(body), `"role":"tool"`) {
				fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"The pictures are ready."},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
				return
			}
			args := `{"description":"Two fixture pictures","count":2}`
			fmt.Fprintf(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"picture-call","type":"function","function":{"name":"image","arguments":%q}}]},"finish_reason":"tool_calls"}]}`+"\n\ndata: [DONE]\n\n", args)
		case "/v1/images/generations":
			pictureCalls.Add(1)
			pictures := make([]map[string]string, len(originals))
			for index, data := range originals {
				pictures[index] = map[string]string{"b64_json": base64.StdEncoding.EncodeToString(data)}
			}
			json.NewEncoder(w).Encode(map[string]any{"data": pictures})
		default:
			http.NotFound(w, r)
		}
	})), &pictureCalls
}

func generatedAppRequests(t *testing.T, server *Server) func(string, string, any, int) appResponseUnit {
	t.Helper()
	sequence := 0
	return func(pairing, route string, body any, status int) appResponseUnit {
		t.Helper()
		sequence++
		payload, _ := json.Marshal(body)
		raw := server.DispatchAppMessage(pairing, []byte(fmt.Sprintf(`{"v":1,"kind":"request","id":"generated-%d","route":%q,"body":%s}`, sequence, route, payload)))
		var response appResponseUnit
		if err := json.Unmarshal(raw, &response); err != nil || response.Status != status {
			t.Fatalf("%s status=%d want=%d, body=%s", route, response.Status, status, response.Body)
		}
		return response
	}
}

func waitGeneratedImageRun(t *testing.T, live <-chan events.Event, run string) broker.GeneratedImages {
	t.Helper()
	deadline := time.NewTimer(20 * time.Second)
	defer deadline.Stop()
	var generated broker.GeneratedImages
	for {
		select {
		case e := <-live:
			if e.RunID != run {
				continue
			}
			switch e.Type {
			case events.ImagesGenerated:
				result, ok := e.Data.(broker.GeneratedImages)
				if !ok || generated.Images != nil {
					t.Fatal("unexpected duplicate or invalid output event")
				}
				generated = result
			case events.RunStopped:
				if e.Data.(map[string]any)["reason"] != "done" {
					t.Fatalf("stand-in run stopped early: %v", e.Data)
				}
				return generated
			}
		case <-deadline.C:
			t.Fatal("waiting for fixture run")
		}
	}
}

func decodeGeneratedImageFile(t *testing.T, response appResponseUnit) struct {
	data         []byte
	next         int64
	mime, digest string
} {
	t.Helper()
	var wire struct {
		Content, SHA256, MIME string
		Next                  int64
	}
	if err := json.Unmarshal(response.Body, &wire); err != nil {
		t.Fatal(err)
	}
	data, err := base64.RawURLEncoding.DecodeString(wire.Content)
	if err != nil {
		t.Fatal(err)
	}
	return struct {
		data         []byte
		next         int64
		mime, digest string
	}{data, wire.Next, wire.MIME, wire.SHA256}
}
