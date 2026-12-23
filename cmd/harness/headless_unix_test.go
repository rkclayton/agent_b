//go:build linux || darwin

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"harness/internal/config"
)

func TestHeadlessLinuxBrowserSessionAndShell361(t *testing.T) {
	binary := os.Getenv("AGENTB_LINUX_TEST_BIN")
	if binary == "" {
		t.Skip("run with the Linux archive's tested executable")
	}
	dir := t.TempDir()
	var calls atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		calls.Add(1)
		request, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			t.Error(err)
			return
		}
		body := string(request)
		if !strings.Contains(body, `"stream":true`) || !strings.Contains(body, "Copy the fixture file and tell me when done.") {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"choices":[{"message":{"content":"Linux fixture"}}]}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		switch {
		case !strings.Contains(body, `"role":"tool"`):
			if !strings.Contains(body, "Use cd to change folders") || !strings.Contains(body, "Use sh syntax") {
				t.Error("shell description did not name the Linux syntax")
			}
			linuxToolCall(w, "fixture-write", "write_file", `{"path":"input.txt","content":"fixture text"}`)
		case !strings.Contains(body, "fixture-shell"):
			linuxToolCall(w, "fixture-shell", "shell", `{"command":"cat input.txt > output.txt && printf 'linux done'"}`)
		default:
			if !strings.Contains(body, "linux done") {
				t.Error("the shell result did not reach the model")
			}
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Linux fixture answer.\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		}
	}))
	t.Cleanup(model.Close)
	cfg := config.Defaults(filepath.Join(dir, "work"))
	cfg.Listen = "127.0.0.1:0"
	cfg.Telemetry.Enabled = true
	cfg.Connections[0].BaseURL = model.URL
	cfg.Connections[0].Model = "fixture-model"
	cfg.Connections[0].ProbeMode = "off"
	cfg.Connections[0].Context.NCtx = 32768
	cfg.Connections[0].Capabilities.Streaming = true
	cfg.Connections[0].Capabilities.ToolCalls = true
	cfg.Context.Accounting = "estimated"
	cfg.Agents[0].ModelAssignment = &config.AgentModelAssignment{ConnectionID: "local"}
	if err := cfg.Save(filepath.Join(dir, "harness.json")); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 18*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "--data-root", dir)
	cmd.Env = append(os.Environ(), "DISPLAY=", "WAYLAND_DISPLAY=", "AGENTB_CONFIG=", "AGENTB_FIXTURE_TELEMETRY=1")
	cmd.Dir = dir
	stderr, err := os.Create(filepath.Join(dir, "fixture-stderr.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer stderr.Close()
	cmd.Stderr = stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	line, err := bufio.NewReader(stdout).ReadString('\n')
	const prefix = "Agent_b listening on "
	const fragment = "#agentb-bootstrap="
	if err != nil || !strings.HasPrefix(line, prefix) || !strings.Contains(line, fragment) {
		diagnostic, _ := os.ReadFile(stderr.Name())
		t.Fatalf("missing headless startup line: %v\n%s", err, diagnostic)
	}
	base, _, _ := strings.Cut(strings.TrimPrefix(line, prefix), ". Forward")
	_, token, _ := strings.Cut(strings.TrimSpace(line), fragment)
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Jar: jar, Timeout: 5 * time.Second}
	call := func(method, route string, value any, want int) []byte {
		t.Helper()
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequestWithContext(ctx, method, base+route, bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		if method == http.MethodPost {
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Origin", base)
			req.Header.Set("X-AgentB-Mutation-Token", token)
		}
		response, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		result, err := io.ReadAll(io.LimitReader(response.Body, 4<<20))
		if err != nil || response.StatusCode != want {
			t.Fatalf("%s %s status = %d, want %d: %v", method, route, response.StatusCode, want, err)
		}
		return result
	}
	call("GET", "/api/state", nil, http.StatusUnauthorized)
	call("GET", "/api/broker", nil, http.StatusUnauthorized)
	call("POST", "/api/browser-session", nil, http.StatusNoContent)
	page := string(call("GET", "/chat?setup=skip", nil, http.StatusOK))
	if !strings.Contains(page, `id="settings-page"`) {
		t.Fatal("packaged chat page did not contain Settings")
	}
	if state := call("GET", "/api/state", nil, http.StatusOK); !bytes.Contains(state, []byte(`"headless":true`)) {
		t.Fatal("browser state did not identify the headless build")
	}
	var created struct {
		Session struct{ ID string } `json:"session"`
	}
	if err := json.Unmarshal(call("POST", "/api/sessions", map[string]string{"agent_id": cfg.DefaultAgentID()}, http.StatusCreated), &created); err != nil || created.Session.ID == "" {
		t.Fatalf("create fixture session: %v", err)
	}
	call("POST", "/api/message", map[string]string{"session_id": created.Session.ID, "text": "Copy the fixture file and tell me when done."}, http.StatusAccepted)
	for {
		state := call("GET", "/api/state?session="+created.Session.ID, nil, http.StatusOK)
		if bytes.Contains(state, []byte("Linux fixture answer.")) {
			break
		}
		select {
		case <-ctx.Done():
			_ = filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
				if err != nil || entry.IsDir() || !strings.HasSuffix(entry.Name(), ".jsonl") {
					return nil
				}
				file, err := os.Open(path)
				if err != nil {
					return nil
				}
				defer file.Close()
				scan := bufio.NewScanner(file)
				for scan.Scan() {
					var event struct {
						Type string
						Data map[string]any
					}
					if json.Unmarshal(scan.Bytes(), &event) == nil && (event.Type == "tool.result" || event.Type == "run.stopped") {
						t.Logf("%s: %v %v %v", event.Type, event.Data["name"], event.Data["reason"], event.Data["preview"])
					}
				}
				return nil
			})
			t.Fatalf("fixture chat did not answer after %d model calls", calls.Load())
		case <-time.After(50 * time.Millisecond):
		}
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	diagnostic, err := os.ReadFile(stderr.Name())
	if err != nil || bytes.Contains(diagnostic, []byte("host window:")) || bytes.Contains(diagnostic, []byte(token)) {
		t.Fatal("headless startup attempted a window or logged its browser token")
	}
}

func TestHeadlessLinuxRefusesNonLoopbackBind361(t *testing.T) {
	cfg := config.Defaults(t.TempDir())
	for _, address := range []string{"0.0.0.0:0", "[::]:0", "192.0.2.1:0"} {
		cfg.Listen = address
		if err := serve(&cfg, http.NotFoundHandler(), nil, "", ""); err == nil || !strings.Contains(err.Error(), "loopback") {
			t.Fatalf("non-loopback bind %q returned %v", address, err)
		}
	}
}

func linuxToolCall(w io.Writer, id, name, arguments string) {
	fmt.Fprintf(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":%q,"type":"function","function":{"name":%q,"arguments":%q}}]},"finish_reason":"tool_calls"}]}`+"\n\ndata: [DONE]\n\n", id, name, arguments)
}
