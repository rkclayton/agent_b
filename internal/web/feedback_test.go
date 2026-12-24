package web

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"harness/internal/events"
)

func TestFeedbackTransport(t *testing.T) {
	t.Setenv("AGENTB_FIXTURE_TELEMETRY", "1")
	t.Setenv("USERNAME", "FixtureAccount")
	server, registry, writers, _, _, _ := consoleServer(t)
	defer writers.Close()
	server.bus.SetSink(nil)
	server.bus.SetDurableSink(writers.WriteRecord, server.projector.Apply, server.projector.MarkStale)
	chat, err := registry.Create("fixture-chat-title", server.ConfigSnapshot().DefaultAgentID(), "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := server.projector.Snapshot(writers.SessionCursors()); err != nil {
		t.Fatal(err)
	}
	server.bus.Publish(events.Event{Type: events.MessageAppended, SessionID: chat.ID, Data: events.MessageAppendData{
		Message: events.Message{ID: "fixture-message", Role: "user", Content: "fixture-user-marker",
			Attachments: []events.Attachment{{Path: "fixture-attachment-marker.txt", Bytes: 32}}},
	}})
	server.bus.Publish(events.Event{Type: events.ModelResponse, SessionID: chat.ID, RunID: "fixture-run", Data: map[string]any{
		"turn": 1, "content": "fixture-answer-marker",
	}})
	state, ok := server.projector.CurrentChat(chat.ID, true)
	if !ok || len(state.Chat) != 2 {
		t.Fatalf("fixture projection: %v, %d entries", ok, len(state.Chat))
	}

	type delivery struct {
		path, synthetic, body string
	}
	deliveries := make(chan delivery, 16)
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		deliveries <- delivery{r.URL.Path, r.Header.Get("X-Agentb-Synthetic"), string(body)}
		switch {
		case strings.Contains(string(body), `"reason":"slow"`):
			w.WriteHeader(http.StatusNotFound)
		case strings.Contains(string(body), `"reason":"other"`):
			w.WriteHeader(http.StatusUnprocessableEntity)
			io.WriteString(w, `{"error":"secret_detected","echo":"fixture-refusal-marker"}`)
		case r.URL.Path == "/v1/feedback/content":
			w.WriteHeader(http.StatusCreated)
			io.WriteString(w, `{"accepted":true,"receipt":"abcdefghijklmnopqrstuvwxyz0123456789","expires_at":"2030-01-01T00:00:00Z"}`)
		case strings.Contains(string(body), `"rating":"positive"`) && len(deliveries) == 2:
			io.WriteString(w, `{"accepted":true}`)
		default:
			w.WriteHeader(http.StatusCreated)
			io.WriteString(w, `{"accepted":true}`)
		}
	}))
	defer receiver.Close()
	t.Setenv("AGENTB_FEEDBACK_FIXTURE_URL", receiver.URL)

	index := 1
	target := feedbackTarget{SessionID: chat.ID, EntryKey: state.Chat[index].Key, Index: &index}
	chatTarget := feedbackTarget{SessionID: chat.ID}
	post := func(path string, target feedbackTarget, body any, status int) *httptest.ResponseRecorder {
		t.Helper()
		raw, err := json.Marshal(map[string]any{"target": target, "body": body})
		if err != nil {
			t.Fatal(err)
		}
		got := postConsole(t, server, "/api/feedback/"+path, string(raw))
		if got.Code != status {
			t.Fatalf("%s returned %d, expected %d: %s", path, got.Code, status, got.Body)
		}
		return got
	}

	rating := feedbackRating{Version: 1, Token: strings.Repeat("a", 32), Scope: "response", Rating: "positive"}
	post("rating", target, rating, http.StatusUnprocessableEntity)
	rating.Consent = true
	wrong := target
	wrong.SessionID = "missing-fixture-chat"
	post("rating", wrong, rating, http.StatusNotFound)
	wrong = target
	wrongIndex := 0
	wrong.Index = &wrongIndex
	post("rating", wrong, rating, http.StatusNotFound)
	if len(deliveries) != 0 {
		t.Fatal("a refused rating reached the receiver")
	}
	post("rating", target, rating, http.StatusCreated)
	post("rating", target, rating, http.StatusOK)
	rating.Token, rating.Scope, rating.Rating, rating.Reason = strings.Repeat("b", 32), "chat", "negative", "presentation"
	post("rating", chatTarget, rating, http.StatusCreated)
	first, retry, chatDelivery := <-deliveries, <-deliveries, <-deliveries
	if first != retry {
		t.Fatal("explicit retry changed the wire request")
	}
	for _, request := range []delivery{first, chatDelivery} {
		var fields map[string]any
		if err := json.Unmarshal([]byte(request.body), &fields); err != nil {
			t.Fatal(err)
		}
		for _, field := range []string{"version", "request_token", "consent", "scope", "rating", "reason"} {
			delete(fields, field)
		}
		if len(fields) != 0 || request.path != "/v1/feedback/rating" || request.synthetic != "1" ||
			strings.Contains(request.body, "fixture-") || strings.Contains(request.body, chat.ID) {
			t.Fatal("unexpected fields or private data in the rating")
		}
	}

	content := feedbackContent{Version: 1, Token: strings.Repeat("c", 32), Consent: true, Comment: "FixtureAccount at 192.168.1.10 and ::1", Excerpt: "Visible prose", ExcerptOK: true}
	post("content", target, content, http.StatusUnprocessableEntity)
	content.Reviewed = true
	post("content", target, content, http.StatusUnprocessableEntity)
	var preview map[string]string
	response := post("preview", target, content, http.StatusOK)
	if err := json.Unmarshal(response.Body.Bytes(), &preview); err != nil || preview["comment"] != "[redacted] at [redacted] and [redacted]" {
		t.Fatalf("unexpected local preview: %v, %v", preview, err)
	}
	content.Comment, content.ExcerptOK = preview["comment"], false
	post("content", target, content, http.StatusUnprocessableEntity)
	content.Comment, content.Excerpt = "Edited visible feedback", ""
	if len(deliveries) != 0 {
		t.Fatal("review or revoked excerpt reached the receiver")
	}
	ack := post("content", target, content, http.StatusCreated)
	sent := <-deliveries
	if !strings.Contains(ack.Body.String(), "abcdefghijklmnopqrstuvwxyz0123456789") || sent.path != "/v1/feedback/content" ||
		sent.synthetic != "1" || !strings.Contains(sent.body, "Edited visible feedback") || strings.Contains(sent.body, "excerpt") {
		t.Fatal("the accepted acknowledgement or exact edited body is wrong")
	}
	content.Comment = "password: fixture-only-value"
	post("preview", target, content, http.StatusUnprocessableEntity)
	content.Comment = strings.Repeat("é", 1025)
	post("preview", target, content, http.StatusRequestEntityTooLarge)
	rating.Reason = "slow"
	post("rating", chatTarget, rating, http.StatusNotFound)
	rating.Reason = "other"
	refused := post("rating", chatTarget, rating, http.StatusUnprocessableEntity)
	if refused.Body.String() != "{\"error\":\"secret_detected\"}\n" {
		t.Fatal("receiver refusal was not reduced to a fixed code")
	}
	<-deliveries
	<-deliveries
	receiver.Close()
	post("rating", chatTarget, rating, http.StatusServiceUnavailable)
	t.Setenv("AGENTB_FEEDBACK_FIXTURE_URL", "https://example.test")
	post("rating", chatTarget, rating, http.StatusNotFound)
}

func TestFeedbackDiagnosticTailAndScrubbing38v(t *testing.T) {
	dir := t.TempDir()
	writers, err := events.NewWriters(filepath.Join(dir, "logs"))
	if err != nil {
		t.Fatal(err)
	}
	defer writers.Close()
	s := Server{writers: writers}
	secret := "sk-" + strings.Repeat("standin", 5)
	answer := "Summary\n" + secret + "\npassword=fixturePass\ntoken: fixtureToken\nhttps://example.org\n192.168.1.10\nsomeone@example.org\nDone"
	journal, _, _ := writers.FeedbackPaths("s1")
	file, err := os.Create(journal)
	if err != nil {
		t.Fatal(err)
	}
	enc := json.NewEncoder(file)
	for i := 0; i < 12000; i++ {
		if err := enc.Encode(map[string]any{"seq": i, "session_id": "s1", "run_id": "r1", "type": "model.request", "data": map[string]any{"turn": i, "model_file": "fixture.gguf", "connection_kind": "fixture", "params": map[string]any{"temperature": 0.4}, "prompt_prefix": secret}}); err != nil {
			t.Fatal(err)
		}
	}
	for i, e := range []struct {
		kind string
		data map[string]any
	}{
		{"model.response", map[string]any{"usage": map[string]any{"completion_tokens": 50}, "generation_ms": 2000}},
		{"tool.result", map[string]any{"ok": false, "class": "not_found", "name": "read_file", "preview": secret}},
		{"tool.result", map[string]any{"ok": false, "class": secret, "name": "read_file"}},
		{"model.refused", map[string]any{"status": 429, "error_type": secret}},
		{"run.stopped", map[string]any{"reason": "model_error", "detail": secret}},
	} {
		if err := enc.Encode(map[string]any{"seq": 12000 + i, "session_id": "s1", "run_id": "r1", "type": e.kind, "data": e.data}); err != nil {
			t.Fatal(err)
		}
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := s.feedbackArchive("s1", "r1", answer, "Why did it stop?\n"+secret+"\npassword=fixturePass")
	if err != nil {
		t.Fatal(err)
	}
	reader, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	if len(reader.File) != 6 || len(raw) > 1<<20 {
		t.Fatal("archive size")
	}
	t.Log("12000 events compressed bytes", len(raw))
	for _, f := range reader.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(r)
		r.Close()
		if err != nil {
			t.Fatal(err)
		}
		for _, marker := range []string{secret, "fixturePass", "fixtureToken", "example.org", "192.168.1.10"} {
			if bytes.Contains(data, []byte(marker)) {
				t.Fatal("private value in", f.Name)
			}
		}
		switch f.Name {
		case "answer.txt":
			if !strings.Contains(string(data), "Summary\n[redacted]") || !strings.HasSuffix(string(data), "Done") {
				t.Fatal("answer")
			}
		case "question.txt":
			if string(data) != "Why did it stop?\n[redacted]\n[redacted]" {
				t.Fatalf("question %q", data)
			}
		case "run.jsonl":
			for _, reason := range []string{"not_found", "unknown", "rate_limited", "model_error"} {
				if !bytes.Contains(data, []byte(`"reason":"`+reason+`"`)) {
					t.Fatal("no reason", reason)
				}
			}
			if len(data) > 512<<10 || !bytes.Contains(data, []byte(`"seq":11999`)) || bytes.Contains(data, []byte(`"seq":0,`)) {
				t.Fatal("tail")
			}
		case "app.json":
			for _, part := range []string{`"ended":"model_error"`, `"scope":"response"`, `"tokens_per_second":25`} {
				if !bytes.Contains(data, []byte(part)) {
					t.Fatal("snapshot lacks", part, string(data))
				}
			}
			if !bytes.Contains(data, []byte(`"tail_only":true`)) || !bytes.Contains(data, []byte(`"temperature":0.4`)) {
				t.Fatal("snapshot")
			}
		}
	}
}

func TestFeedbackNamesTheSystemItCameFrom(t *testing.T) {
	for goos, want := range map[string]string{"windows": "windows", "darwin": "macos", "linux": "linux"} {
		if got := feedbackClient(goos); got != want {
			t.Fatalf("%s: %s", goos, got)
		}
	}
}
