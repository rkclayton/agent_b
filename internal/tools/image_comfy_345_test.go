package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/llm"
	"harness/internal/session"
)

// Item 345 check 4: the resolver's order — a chosen provider, the chat's own
// image connection, then a configured one with a local one first; a model that
// only reads pictures never counts.
func TestTheImageBackendIsResolvedInOneOrder345(t *testing.T) {
	text := config.Connection{ID: "text", BaseURL: "http://192.168.1.10:8080"}
	vision := config.Connection{ID: "vision", BaseURL: "http://127.0.0.1:9000", ReadsImages: true}
	remote := config.Connection{ID: "remote", BaseURL: "https://images.example.org"}
	remote.Capabilities.Images = true
	local := config.Connection{ID: "local", BaseURL: "http://127.0.0.1:7000"}
	local.Capabilities.Images = true
	cfg := config.Config{Connections: []config.Connection{text, vision, remote, local}}

	if backend, ok := ResolveImageBackend(cfg, "text"); !ok || backend.Connection.ID != "local" || backend.Source != "configured" {
		t.Fatalf("a text chat with local and remote image servers: %+v %v", backend, ok)
	}
	if backend, ok := ResolveImageBackend(cfg, "remote"); !ok || backend.Connection.ID != "remote" || backend.Source != "chat" {
		t.Fatalf("a chat on an image connection keeps it: %+v", backend)
	}
	chosen := cfg
	chosen.Images.Connection = "remote"
	if backend, ok := ResolveImageBackend(chosen, "text"); !ok || backend.Connection.ID != "remote" || backend.Source != "chosen" {
		t.Fatalf("the chosen connection wins: %+v", backend)
	}
	comfy := cfg
	comfy.Images = config.Images{Provider: "comfyui", ComfyUI: config.ComfyUI{URL: "http://127.0.0.1:8188", Workflow: "w.json", PromptNode: "6", OutputNode: "9"}}
	if backend, ok := ResolveImageBackend(comfy, "text"); !ok || backend.Kind != "comfyui" || backend.Edit {
		t.Fatalf("ComfyUI without an image input: %+v", backend)
	}
	none := config.Config{Connections: []config.Connection{text, vision}}
	if _, ok := ResolveImageBackend(none, "vision"); ok {
		t.Fatal("a model that reads pictures was taken for one that makes them")
	}
}

// comfyStandIn plays the ComfyUI API: /prompt validates and queues, /history
// reports the job after two polls, /view returns the picture, /upload/image
// takes an input picture.
type comfyStandIn struct {
	server  *httptest.Server
	mu      sync.Mutex
	jobs    map[string]map[string]any
	polls   map[string]int
	uploads []string
	never   bool
	prompts []string
}

func newComfyStandIn(t *testing.T) *comfyStandIn {
	t.Helper()
	comfy := &comfyStandIn{jobs: map[string]map[string]any{}, polls: map[string]int{}}
	comfy.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		comfy.mu.Lock()
		defer comfy.mu.Unlock()
		switch {
		case r.URL.Path == "/prompt":
			var body struct {
				Prompt map[string]any `json:"prompt"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			node, _ := body.Prompt["6"].(map[string]any)
			inputs, _ := node["inputs"].(map[string]any)
			if inputs == nil || inputs["text"] == "" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"message":"Prompt outputs failed validation"},"node_errors":{"6":{}}}`))
				return
			}
			id := fmt.Sprintf("job-%d", len(comfy.jobs)+1)
			comfy.jobs[id] = body.Prompt
			comfy.prompts = append(comfy.prompts, fmt.Sprint(inputs["text"]))
			_ = json.NewEncoder(w).Encode(map[string]any{"prompt_id": id, "number": len(comfy.jobs)})
		case strings.HasPrefix(r.URL.Path, "/history/"):
			id := strings.TrimPrefix(r.URL.Path, "/history/")
			comfy.polls[id]++
			if comfy.never || comfy.polls[id] < 2 {
				_, _ = w.Write([]byte(`{}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{id: map[string]any{
				"outputs": map[string]any{"9": map[string]any{"images": []any{map[string]any{"filename": id + ".png", "subfolder": "", "type": "output"}}}},
				"status":  map[string]any{"status_str": "success", "completed": true}}})
		case r.URL.Path == "/view":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(imageFixturePNG)
		case r.URL.Path == "/upload/image":
			_ = r.ParseMultipartForm(1 << 20)
			file, header, err := r.FormFile("image")
			if err == nil {
				_, _ = io.ReadAll(file)
				comfy.uploads = append(comfy.uploads, header.Filename)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"name": "uploaded.png", "subfolder": ""})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(comfy.server.Close)
	return comfy
}

func comfyWorkflowFile(t *testing.T) string {
	t.Helper()
	workflow := `{"3":{"class_type":"KSampler","inputs":{"seed":5,"steps":20}},"6":{"class_type":"CLIPTextEncode","inputs":{"text":"placeholder","clip":["4",1]}},"9":{"class_type":"SaveImage","inputs":{"images":["8",0]}},"10":{"class_type":"LoadImage","inputs":{"image":"none.png"}}}`
	path := filepath.Join(t.TempDir(), "workflow.json")
	if err := os.WriteFile(path, []byte(workflow), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// Item 345 check 4: ComfyUI behind the image tool — the prompt goes into the
// mapped node, the job is followed by its prompt_id through /history, the
// picture comes from /view into the chat folder; other inputs are kept;
// editing uploads the picture only when the workflow has an image input;
// validation failures, an unreachable server and a job that never finishes
// each end with their own sentence; two jobs at once each get their picture.
func TestComfyUIMakesPicturesThroughTheImageTool345(t *testing.T) {
	comfy := newComfyStandIn(t)
	workflow := comfyWorkflowFile(t)
	cfg := config.Defaults(t.TempDir())
	cfg.Images = config.Images{Provider: "comfyui", ComfyUI: config.ComfyUI{URL: comfy.server.URL, Workflow: workflow, PromptNode: "6", OutputNode: "9"}}
	tool := NewImage()
	tool.Configure(cfg)
	item := &session.Session{ID: "chat", ConnectionID: cfg.Connections[0].ID, Workspace: t.TempDir(), ToolCalls: map[string]int{}, ToolsEnabled: map[string]bool{"image": true}}
	item.ResetRunTouches()

	out, err := tool.Call(context.Background(), item, map[string]any{"description": "a red dot"})
	if err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob(filepath.Join(item.Workspace, "image-*.png"))
	if len(files) != 1 || !strings.Contains(out, filepath.Base(files[0])) {
		t.Fatalf("out=%q files=%v", out, files)
	}
	comfy.mu.Lock()
	job := comfy.jobs["job-1"]
	comfy.mu.Unlock()
	sampler := job["3"].(map[string]any)["inputs"].(map[string]any)
	if job["6"].(map[string]any)["inputs"].(map[string]any)["text"] != "a red dot" || sampler["steps"] != float64(20) {
		t.Fatalf("the workflow was not kept but for the prompt: %v", job)
	}
	if strings.Contains(tool.DescriptionFor(nil), "change") {
		t.Fatal("editing was offered by a workflow without an image input")
	}
	if _, err := tool.Call(context.Background(), item, map[string]any{"description": "change it", "pictures": []any{filepath.Base(files[0])}}); err == nil || !strings.Contains(err.Error(), "no image input") {
		t.Fatalf("an edit without an image input: %v", err)
	}

	// with an image input, a picture is uploaded and the workflow points at it
	cfg.Images.ComfyUI.ImageNode = "10"
	tool.Configure(cfg)
	if !strings.Contains(tool.DescriptionFor(nil), "change") {
		t.Fatal("editing was not offered with an image input")
	}
	if _, err := tool.Call(context.Background(), item, map[string]any{"description": "make it blue", "pictures": []any{filepath.Base(files[0])}}); err != nil {
		t.Fatal(err)
	}
	comfy.mu.Lock()
	edited := comfy.jobs["job-2"]
	uploads := len(comfy.uploads)
	comfy.mu.Unlock()
	if uploads != 1 || edited["10"].(map[string]any)["inputs"].(map[string]any)["image"] != "uploaded.png" {
		t.Fatalf("uploads=%d edit job=%v", uploads, edited["10"])
	}

	// two jobs at once
	var group sync.WaitGroup
	errs := make(chan error, 2)
	for index := range 2 {
		group.Add(1)
		go func() {
			defer group.Done()
			other := &session.Session{ID: fmt.Sprintf("c%d", index), ConnectionID: cfg.Connections[0].ID, Workspace: t.TempDir(), ToolCalls: map[string]int{}, ToolsEnabled: map[string]bool{"image": true}}
			other.ResetRunTouches()
			_, err := tool.Call(context.Background(), other, map[string]any{"description": fmt.Sprintf("job %d", index)})
			errs <- err
		}()
	}
	group.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("an overlapping job: %v", err)
		}
	}

	// a refused workflow names its nodes
	_, err = llm.ComfyImages(context.Background(), llm.ComfyRequest{BaseURL: comfy.server.URL, Workflow: map[string]any{"6": map[string]any{"inputs": map[string]any{}}, "9": map[string]any{}}, PromptNode: "6", OutputNode: "9", Prompt: ""})
	if err == nil || !strings.Contains(err.Error(), "refused") || !strings.Contains(err.Error(), "6") {
		t.Fatalf("validation: %v", err)
	}
	// an unreachable server
	_, err = llm.ComfyImages(context.Background(), llm.ComfyRequest{BaseURL: "http://127.0.0.1:1", Workflow: map[string]any{"6": map[string]any{}, "9": map[string]any{}}, PromptNode: "6", OutputNode: "9", Prompt: "x"})
	if err == nil || !strings.Contains(err.Error(), "did not answer") {
		t.Fatalf("unreachable: %v", err)
	}
	// a job that never finishes ends at the bound
	comfy.mu.Lock()
	comfy.never = true
	comfy.mu.Unlock()
	started := time.Now()
	_, err = llm.ComfyImages(context.Background(), llm.ComfyRequest{BaseURL: comfy.server.URL, Workflow: map[string]any{"6": map[string]any{"inputs": map[string]any{}}, "9": map[string]any{}}, PromptNode: "6", OutputNode: "9", Prompt: "x", Wait: 600 * time.Millisecond})
	if err == nil || !strings.Contains(err.Error(), "did not finish") || time.Since(started) > 3*time.Second {
		t.Fatalf("bounded wait: %v after %s", err, time.Since(started))
	}
}
