package agent

import (
	"encoding/json"
	"harness/internal/events"
	"harness/internal/llm"
	"harness/internal/session"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCapturePlaceOnlyInModelAttachment354(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "docs", "capture-v1-vectors.json"))
	if err != nil {
		t.Fatal(err)
	}
	var vectors []struct{ Capture json.RawMessage }
	if err = json.Unmarshal(b, &vectors); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err = os.Mkdir(filepath.Join(root, "attachments"), 0700); err != nil {
		t.Fatal(err)
	}
	path := "attachments/capture-00000000000000000000000000000001.capture.json"
	if err = os.WriteFile(filepath.Join(root, path), vectors[0].Capture, 0600); err != nil {
		t.Fatal(err)
	}
	m := events.Message{Role: "user", Content: "pull the totals", Attachments: []events.Attachment{{Path: path, Bytes: int64(len(vectors[0].Capture))}}}
	s := &session.Session{Workspace: root, Messages: []events.Message{m}}
	out := requestMessage(nil, s, m)
	body := out.Content.(string)
	if !strings.Contains(body, placePrefix) || !strings.Contains(body, "Fixture") || !strings.Contains(body, "accuracy 5 m") {
		t.Fatal("model missing capture place")
	}
	diag := diagnosticMessages([]llm.Message{out})[0].Content.(string)
	if strings.Contains(diag, "Fixture") || strings.Contains(diag, placePrefix) || !strings.Contains(diag, "pull the totals") {
		t.Fatal("unexpected diagnostic text")
	}
	if !untrustedAttachmentRead(s, map[string]any{"path": path}) {
		t.Fatal("capture evidence lost outside-content status")
	}
}
