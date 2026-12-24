package web

import (
	"archive/zip"
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"mime/multipart"
	"net/textproto"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"harness/internal/buildinfo"
	"harness/internal/events"
	"harness/internal/telemetry"
	"harness/internal/tools"
)

var privateDiagnosticLine = regexp.MustCompile(`(?i)password|passwd|secret|(?:api|private|access|ssh|session)[ _-]*key|\bkey\b|token|authorization|bearer|cookie|credential|\b[a-z0-9_-]{28,}\b|[a-z0-9-]+\.[a-z]{2,}\b|\S+@\S+|://`)

func diagnosticText(text string) string {
	if strings.Contains(text, "PRIVATE KEY") {
		return "[redacted]"
	}
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		if privateDiagnosticLine.MatchString(l) || feedbackSecrets.MatchString(l) {
			lines[i] = "[redacted]"
		}
	}
	return redactFeedback(telemetry.RedactFull(strings.Join(lines, "\n")), []string{os.Getenv("USERNAME"), os.Getenv("USER")})
}

// diagnosticReason says why in a fixed word, never in the event's own sentence.
func diagnosticReason(kind string, data map[string]any) string {
	switch kind {
	case "tool.result":
		if class, _ := data["class"].(string); data["ok"] == false {
			if tools.ValidFailureClass(class) {
				return class
			}
			return "unknown"
		}
	case "model.refused":
		status, _ := data["status"].(float64)
		switch {
		case status == 400 || status == 422:
			return "bad_request"
		case status == 401 || status == 403:
			return "sign_in_refused"
		case status == 404:
			return "not_found"
		case status == 413:
			return "too_large"
		case status == 429:
			return "rate_limited"
		case status >= 500:
			return "server_error"
		}
		return "refused"
	case "run.stopped":
		if reason, _ := data["reason"].(string); slices.Contains(events.StopReasons, reason) {
			return reason
		}
		return "unknown"
	}
	return ""
}

func feedbackClient(goos string) string {
	if goos == "darwin" {
		return "macos"
	}
	return goos
}

// Keep event timing and counts. Raw tool arguments, prompts and returned data
// can contain credentials even when their field names look harmless.
func diagnosticEvents(path, chat, run string, limit int, app map[string]any) []byte {
	file, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	start := max(0, info.Size()-(16<<20))
	scan := bufio.NewScanner(io.NewSectionReader(file, start, info.Size()-start))
	scan.Buffer(nil, 16<<20)
	if start > 0 {
		scan.Scan()
		app["tail_only"] = true
	}
	var buf bytes.Buffer
	var written, generated float64
	for scan.Scan() {
		var e struct {
			Seq     int64
			TS      string
			Type    string
			Session string `json:"session_id"`
			Run     string `json:"run_id"`
			Data    map[string]any
		}
		if json.Unmarshal(scan.Bytes(), &e) != nil || e.Session != chat || run != "" && e.Run != run {
			continue
		}
		if run == "" && !strings.Contains(e.Type, "error") && !strings.Contains(e.Type, "fail") && e.Data["error"] == nil {
			continue
		}
		row := map[string]any{"seq": e.Seq, "ts": e.TS, "type": e.Type}
		for _, k := range []string{"turn", "ms", "ok", "bytes", "tokens", "message_count", "tool_count", "n_ctx", "est_prompt_tokens", "argument_ms", "status_code", "duration_ms"} {
			switch v := e.Data[k].(type) {
			case float64, bool:
				row[k] = v
			}
		}
		if name, ok := e.Data["name"].(string); ok && (e.Type == "tool.call" || e.Type == "tool.result") && len(name) <= 48 {
			row["tool"] = diagnosticText(name)
		}
		if e.Data["error"] != nil {
			row["error"] = true
		}
		if reason := diagnosticReason(e.Type, e.Data); reason != "" {
			row["reason"] = reason
			if run != "" && e.Type == "run.stopped" {
				app["ended"] = reason
			}
		}
		if run != "" && e.Type == "model.response" {
			usage, _ := e.Data["usage"].(map[string]any)
			tokens, _ := usage["completion_tokens"].(float64)
			if ms, _ := e.Data["generation_ms"].(float64); ms > 0 && tokens > 0 {
				written, generated = written+tokens, generated+ms
				app["tokens_per_second"] = math.Round(written/generated*10000) / 10
			}
		}
		if run != "" && e.Type == "model.request" {
			for _, k := range []string{"connection_kind", "model_file"} {
				if v, ok := e.Data[k].(string); ok {
					name := filepath.Base(strings.ReplaceAll(v, "\\", "/"))
					if k == "model_file" {
						name = strings.TrimSuffix(name, ".gguf")
					}
					if len(name) <= 256 {
						app[k] = diagnosticText(name)
					}
				}
			}
			params, _ := e.Data["params"].(map[string]any)
			for _, k := range []string{"max_tokens", "temperature", "top_p", "top_k", "min_p", "presence_penalty", "repeat_penalty", "reasoning"} {
				switch v := params[k].(type) {
				case float64, bool:
					app[k] = v
				}
			}
		}
		json.NewEncoder(&buf).Encode(row)
		for buf.Len() > limit {
			buf.ReadBytes('\n')
			app["tail_only"] = true
		}
	}
	if scan.Err() != nil {
		app["tail_only"] = true
	}
	return buf.Bytes()
}

func (s *Server) feedbackArchive(id, run, answer, question string) ([]byte, error) {
	journal, chat, app := s.writers.FeedbackPaths(id)
	snapshot := map[string]any{"version": buildinfo.Current().Tag, "windows": osVersion(), "tail_only": false, "scope": "response"}
	if s.registry != nil {
		if chat, ok := s.registry.Get(id); ok {
			snapshot["permission_mode"] = chat.Permissions()
		}
	}
	if len(question) > 128<<10 {
		question = question[:128<<10]
	}
	if len(answer) > 128<<10 {
		answer = answer[:128<<10]
		snapshot["answer_truncated"] = true
	}
	s.mu.RLock()
	var keys []string
	if s.cfg != nil {
		for _, c := range s.cfg.Connections {
			if len(c.APIKey) > 3 {
				keys = append(keys, c.APIKey)
			}
		}
	}
	s.mu.RUnlock()
	for _, key := range keys {
		if strings.Contains(answer, key) {
			answer = "[redacted]"
		}
		if strings.Contains(question, key) {
			question = "[redacted]"
		}
	}
	files := []struct {
		name string
		data []byte
	}{
		{"answer.txt", []byte(diagnosticText(answer))},
		{"run.jsonl", diagnosticEvents(journal, id, run, 512<<10, snapshot)},
		{"chat.jsonl", diagnosticEvents(chat, id, run, 192<<10, snapshot)},
		{"errors.jsonl", diagnosticEvents(app, id, "", 64<<10, snapshot)},
		{"app.json", nil},
		{"question.txt", []byte(diagnosticText(question))},
	}
	if len(files[5].data) > 128<<10 {
		files[5].data = files[5].data[:128<<10]
	}
	if len(files[0].data) > 128<<10 {
		files[0].data = files[0].data[:128<<10]
		snapshot["answer_truncated"] = true
	}
	snapshot["run_found"] = len(files[1].data) > 0
	snapshot["log_found"] = len(files[2].data) > 0
	files[4].data, _ = json.Marshal(snapshot)
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, file := range files {
		w, err := z.Create(file.name)
		if err != nil {
			return nil, err
		}
		if _, err = w.Write(file.data); err != nil {
			return nil, err
		}
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	if buf.Len() > 1<<20 {
		return nil, errors.New("diagnostic size")
	}
	return buf.Bytes(), nil
}

func diagnosticForm(body feedbackContent, archive []byte) ([]byte, string, error) {
	var buf bytes.Buffer
	form := multipart.NewWriter(&buf)
	part, err := form.CreateFormField("feedback")
	if err != nil {
		return nil, "", err
	}
	if err = json.NewEncoder(part).Encode(struct {
		feedbackContent
		Client string `json:"client"`
		Build  string `json:"build"`
	}{body, feedbackClient(runtime.GOOS), buildinfo.Current().Tag}); err != nil {
		return nil, "", err
	}
	file, err := form.CreatePart(textproto.MIMEHeader{"Content-Type": {"application/zip"}, "Content-Disposition": {`form-data; name="diagnostics"; filename="diagnostics.zip"`}})
	if err != nil {
		return nil, "", err
	}
	if _, err = file.Write(archive); err != nil {
		return nil, "", err
	}
	err = form.Close()
	return buf.Bytes(), form.FormDataContentType(), err
}
