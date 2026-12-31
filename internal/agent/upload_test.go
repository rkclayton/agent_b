package agent

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/memory"
	"harness/internal/session"
	"harness/internal/tools"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type uploadHistory struct{ chat *session.Session }

func (h uploadHistory) ReadChatHistory(_, _ string, start, limit int) (events.ChatHistoryResult, error) {
	m := h.chat.MessagesCopy()
	return events.ChatHistoryResult{Total: len(m), Entries: m[start:min(start+limit, len(m))]}, nil
}

type uploadPage struct{ *tools.Fetch }

func (uploadPage) CallDetailed(context.Context, *session.Session, map[string]any) tools.CallDetail {
	return tools.CallDetail{Content: "recorded web page", Untrusted: true}
}

func TestUploadSidecarReplacementAndHelper(t *testing.T) {
	root := t.TempDir()
	parent := &session.Session{Workspace: root}
	child := &session.Session{Workspace: root, AttachmentOwner: parent}
	if err := os.Mkdir(filepath.Join(root, "attachments"), 0700); err != nil {
		t.Fatal(err)
	}
	file := events.Attachment{Path: "attachments/example.png", UserAttached: true, TextSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte("original")))}
	parent.Append(events.Message{Role: "user", Attachments: []events.Attachment{file}})
	relative := file.Path + ".txt"
	if text := pictureText(parent, file, relative); text != "" {
		t.Fatalf("missing text: %s", text)
	}
	reader := tools.NewReadFile(config.Defaults(root).Tools.ReadFile)
	for _, data := range []string{"original", "changed"} {
		if err := os.WriteFile(filepath.Join(root, relative), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		detail := reader.CallDetailed(t.Context(), child, map[string]any{"path": relative})
		if detail.Err != nil || detail.Untrusted != (data == "changed") || (detail.Metadata["user_attachment_read"] == true) != (data == "original") {
			t.Fatalf("%s: %+v", data, detail)
		}
		if data == "changed" && pictureText(parent, file, relative) != "" {
			t.Fatal("replacement used for OCR")
		}
	}
}

func TestUploadedPictureAndRecallBeforeCommands(t *testing.T) {
	for _, web := range []bool{false, true} {
		t.Run(fmt.Sprintf("fetch_%t", web), func(t *testing.T) {
			root := t.TempDir()
			cfg := config.Defaults(root)
			cfg.Context.Accounting, cfg.Approval.Mode = "estimated", config.ApprovalModeBoundaryOnly
			cfg.Memory.Dir = t.TempDir()
			if err := os.Mkdir(filepath.Join(root, "attachments"), 0700); err != nil {
				t.Fatal(err)
			}
			img, ocr := smallPNG(t), []byte("screenshotword\n"+strings.Repeat("image evidence\n", 340))
			for name, data := range map[string][]byte{"image.png": img, "image.png.txt": ocr} {
				if err := os.WriteFile(filepath.Join(root, "attachments", name), data, 0600); err != nil {
					t.Fatal(err)
				}
			}
			file := events.Attachment{Path: "attachments/image.png", UserAttached: true, Bytes: int64(len(img)), SHA256: fmt.Sprintf("%x", sha256.Sum256(img)), TextSHA256: fmt.Sprintf("%x", sha256.Sum256(ocr))}
			var step, refused atomic.Int32
			model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				if strings.Contains(string(raw), "image_url") {
					refused.Add(1)
					http.Error(w, `{"error":{"message":"invalid image data:image/png;base64,AAAA"}}`, 400)
					return
				}
				n := step.Add(1)
				if !strings.Contains(string(raw), "screenshotword") {
					t.Error("OCR missing from retry or follow-up")
				}
				name, args := "run_script", map[string]any{"language": "node", "source": fmt.Sprintf("console.log(%d)", n)}
				switch n {
				case 1:
					name, args = "read_file", map[string]any{"path": file.Path + ".txt"}
				case 2:
					if web {
						name, args = "fetch_url", map[string]any{"url": "https://example.org/"}
					}
				case 3:
					if !web {
						name, args = "recall", map[string]any{"query": "screenshotword"}
					}
				}
				if n > 4 || web && n > 3 {
					writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": "done"}, "finish_reason": "stop"}}, "usage": map[string]any{"prompt_tokens": 100, "completion_tokens": 1}})
					return
				}
				encoded, _ := json.Marshal(args)
				call := map[string]any{"index": 0, "id": fmt.Sprintf("t%d", n), "type": "function", "function": map[string]any{"name": name, "arguments": string(encoded)}}
				writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"tool_calls": []any{call}}, "finish_reason": "tool_calls"}}, "usage": map[string]any{"prompt_tokens": 100, "completion_tokens": 10}})
			}))
			defer model.Close()
			c := cfg.Connections[0]
			c.ID, c.BaseURL, c.Model = "main", model.URL, "fixture"
			c.ReadsImages, c.AttachmentHandling = true, "auto"
			c.Capabilities.NCtx, c.Capabilities.Streaming, c.Capabilities.ToolCalls = 32768, true, true
			c.Context.NCtx, c.Context.ReserveOutput = 32768, 2048
			cfg.Connections = []config.Connection{c}
			chat := &session.Session{ID: "chat", OwnerID: config.NewAgentOwnerID(), ConnectionID: "main", Workspace: root, Runnable: true, ToolsEnabled: map[string]bool{"read_file": true, "recall": true, "run_script": true, "fetch_url": true}, ToolCalls: map[string]int{}, SchemaTokens: map[string]int{}, MarginalTokens: map[string]int{}}
			msg := events.Message{ID: "task", Role: "user", Category: "history", Content: "describe", Attachments: []events.Attachment{file}}
			chat.Append(msg)
			snapshot := func() config.Config { return cfg }
			recall := tools.NewRecall(memory.New(t.TempDir(), snapshot, nil), func() tools.ChatHistoryReader { return uploadHistory{chat} })
			shell := tools.NewShell(cfg.Shell)
			shell.Configure(cfg)
			bus := newCapturedBus()
			runner := NewRunner(bus.Bus, tools.New(tools.NewReadFile(cfg.Tools.ReadFile), tools.NewRunScript(shell), recall, uploadPage{tools.NewFetch(config.FetchTool{})}), &PromptRenderer{text: "system"}, cfg.Connection, snapshot)
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			done := make(chan string, 1)
			go func() { reason, detail, _ := runner.Run(ctx, chat, "run"); done <- reason + detail }()
			cards := map[string]bool{}
		wait:
			for {
				select {
				case result := <-done:
					if !strings.HasPrefix(result, "done") {
						t.Fatal(result)
					}
					break wait
				case <-time.After(30 * time.Millisecond):
					for _, e := range bus.Recent(chat.ID) {
						if e.Type == events.ApprovalRequired {
							d := e.Data.(map[string]any)
							id := d["call_id"].(string)
							if !cards[id] {
								cards[id] = true
								_ = runner.gate.Decide(chat.ID, id, "deny")
							}
						}
					}
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}
			lines := 0
			for _, e := range bus.Recent(chat.ID) {
				if e.Type == events.ModelRetry {
					d := e.Data.(map[string]any)
					if d["reason"] == "attachment_as_text" {
						lines++
						if strings.Contains(fmt.Sprint(d), "AAAA") {
							t.Error("image leaked")
						}
					}
				}
			}
			if refused.Load() != 1 || lines != 1 || web != chat.ExternalContentSeen() || web != (len(cards) == 1) || len(cards) > 1 {
				t.Errorf("refused=%d notices=%d outside=%v cards=%v", refused.Load(), lines, chat.ExternalContentSeen(), cards)
			}
			counts := map[string]int{}
			for _, m := range chat.MessagesCopy() {
				if m.Role == "tool" {
					counts[m.Name]++
					if m.OK == nil || !*m.OK || m.Name == "recall" && !strings.Contains(m.Content, "screenshotword") {
						if !web || m.Name != "run_script" {
							t.Errorf("%s: %.180s", m.Name, m.Content)
						}
					}
				}
			}
			if !web && (counts["run_script"] != 2 || counts["recall"] != 1) || web && counts["fetch_url"] != 1 {
				t.Error(counts)
			}
			msg.ID = "again"
			chat.Append(msg)
			if reason, detail, _ := runner.Run(ctx, chat, "second"); reason != "done" || refused.Load() != 2 {
				t.Fatalf("new run %s %s refusals %d", reason, detail, refused.Load())
			}
		})
	}
}
