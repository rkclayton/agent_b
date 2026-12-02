package web

import (
	"bytes"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/events"
)

func TestSharedShellIsServedOnEveryRoute(t *testing.T) {
	webDir := filepath.Join("..", "..", "web")
	cfg := config.Defaults(t.TempDir())
	root := t.TempDir()
	server := newTestServer(t, &cfg, filepath.Join(root, "harness.json"), webDir, RuntimeRoots{Application: webDir, Data: root, Workspace: cfg.Workspace}, events.NewBus())

	// Item 2gk (v1.2.3): both routes of the served document show the chat now;
	// the page that "/" used to open is dissolved into Settings.
	// Item 2no: and so is the Plan. /plan still answers — a bookmark and a deep link
	// still exist — and it serves the SAME document, which opens Settings on its Plan
	// section. There is no second page left to serve.
	for _, item := range []struct{ path, page string }{
		{"/", "chat"}, {"/chat", "chat"},
	} {
		request := httptest.NewRequest(http.MethodGet, item.path, nil)
		response := httptest.NewRecorder()
		server.Handler().ServeHTTP(response, request)
		body := response.Body.String()
		if response.Code != http.StatusOK {
			t.Fatalf("GET %s status=%d", item.path, response.Code)
		}
		if !strings.Contains(body, `id="app-shell"`) || !strings.Contains(body, `data-page="`+item.page+`"`) {
			t.Fatalf("GET %s does not contain the %s shared shell", item.path, item.page)
		}
		_, composer, found := strings.Cut(body, `<footer id="chat-composer"`)
		footer, _, closed := strings.Cut(composer, "</footer>")
		if !found || !closed || !strings.Contains(footer, `id="chat-agent-choice"`) || strings.Count(body, `id="chat-agent-choice"`) != 1 {
			t.Fatalf("GET %s must serve one agent selector in the composer", item.path)
		}
	}
	removed := httptest.NewRecorder()
	server.Handler().ServeHTTP(removed, httptest.NewRequest(http.MethodGet, "/plan", nil))
	if removed.Code != http.StatusNotFound {
		t.Fatalf("retired document returned %d", removed.Code)
	}
	source, err := os.ReadFile(filepath.Join(webDir, "js", "shell.js"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(source)
	if !strings.Contains(text, "right.append(windowControls)") || strings.Contains(text, "right.append(session") || strings.Contains(text, "folderMenu") || strings.Contains(text, "right.append(stop") || strings.Contains(text, "shell-operator-status") || strings.Contains(text, "shell-settings") {
		t.Fatalf("shared shell right slot must contain only the native-frame glyphs")
	}
	// Item 2w6: Repos is a top-level SETTINGS SECTION, so the strip draws no
	// static surface at all and the one-entry pages nav stays gone. The entry and its
	// chip are asserted where they live, in settings.js.
	if strings.Contains(text, "visibleStaticSurfaces") || strings.Contains(text, `node("nav", "shell-pages")`) {
		t.Fatalf("the strip must be chats only, and the one-entry pages nav must be gone")
	}
	if strings.Contains(text, `helpLabel.textContent = "Help"`) || strings.Contains(text, `href = "/help/`) || strings.Contains(text, `textContent = "Reference"`) || strings.Contains(text, `textContent = "Rules"`) {
		t.Fatalf("the chat dropdown must contain no Help, Reference, or Rules surface")
	}
	settingsSource, err := os.ReadFile(filepath.Join(webDir, "js", "settings.js"))
	if err != nil {
		t.Fatal(err)
	}
	// Item 30v: Repos is no longer a Settings entry; its repositories list sits on Storage.
	if strings.Contains(string(settingsSource), `["repos", "Repos"]`) || !strings.Contains(string(settingsSource), `["storage", "Storage"]`) {
		t.Fatalf("Repos must not be a Settings entry, and Storage must be")
	}
	if strings.Contains(string(settingsSource), `["rules", "Rules"]`) {
		t.Fatalf("Rules must remain a document, not a Settings entry")
	}
}

func TestRequestWatchdogRecordsOneBoundedStackAndSkipsStreams2ry(t *testing.T) {
	if appRequestWatchdogDelay != 30*time.Second {
		t.Fatalf("watchdog delay=%s", appRequestWatchdogDelay)
	}
	var recorded bytes.Buffer
	root := t.TempDir()
	cfg := config.Defaults(root)
	server := newTestServer(t, &cfg, filepath.Join(root, "harness.json"), filepath.Join("..", "..", "web"), RuntimeRoots{Application: root, Data: root, Workspace: cfg.Workspace}, events.NewBus())
	server.pageMeasurements.requestWatchdogAfter = 30 * time.Millisecond
	var recordedMu sync.Mutex
	server.pageMeasurements.requestWatchdogLog = func(value string) {
		recordedMu.Lock()
		recorded.WriteString(value)
		recordedMu.Unlock()
	}

	for _, path := range []string{"/api/config", "/api/events", "/api/speech/stream"} {
		recordedMu.Lock()
		recorded.Reset()
		recordedMu.Unlock()
		release, done := make(chan struct{}), make(chan struct{})
		var next http.Handler = http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release })
		body := "private fixture chat text"
		if path == "/api/config" {
			server.mu.Lock()
			next = http.HandlerFunc(server.config)
			body = `{"chat":{"typeface":"Arial"},"fixture":"private fixture chat text"}`
		}
		handler := server.requestWatchdog(next)
		request := httptest.NewRequest(http.MethodPost, path+"?private=fixture", strings.NewReader(body))
		go func() { handler.ServeHTTP(httptest.NewRecorder(), request); close(done) }()
		time.Sleep(80 * time.Millisecond)
		if path == "/api/config" {
			server.mu.Unlock()
		} else {
			close(release)
		}
		<-done
		recordedMu.Lock()
		output := recorded.String()
		recordedMu.Unlock()
		if path != "/api/config" {
			if output != "" {
				t.Fatalf("long-lived route %s was recorded: %s", path, output)
			}
			continue
		}
		if strings.Count(output, "stuck app request route=/api/config") != 1 || !strings.Contains(output, "open_for=") || !strings.Contains(output, "sync.(*RWMutex).Lock") || !strings.Contains(output, "(*Server).config") {
			t.Fatalf("watchdog record=%q", output)
		}
		if len(output) >= 1<<20 || strings.Contains(output, "private fixture") {
			t.Fatalf("watchdog record was unbounded or carried request text: bytes=%d", len(output))
		}
		t.Logf("bounded watchdog record bytes=%d", len(output))
	}
}

func TestOperatorHeaderAssetsAreServedAtDeclaredDimensions(t *testing.T) {
	webDir := filepath.Join("..", "..", "web")
	cfg := config.Defaults(t.TempDir())
	root := t.TempDir()
	server := newTestServer(t, &cfg, filepath.Join(root, "harness.json"), webDir, RuntimeRoots{Application: webDir, Data: root, Workspace: cfg.Workspace}, events.NewBus())

	for _, item := range []struct {
		path string
		size int
	}{
		{"/static/assets/operator-off-24.png", 24},
		{"/static/assets/operator-off-48.png", 48},
		{"/static/assets/operator-on-24.png", 24},
		{"/static/assets/operator-on-48.png", 48},
	} {
		request := httptest.NewRequest(http.MethodGet, item.path, nil)
		response := httptest.NewRecorder()
		server.Handler().ServeHTTP(response, request)
		if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "image/png" {
			t.Fatalf("GET %s status=%d content-type=%q", item.path, response.Code, response.Header().Get("Content-Type"))
		}
		decoded, err := png.DecodeConfig(response.Body)
		if err != nil {
			t.Fatalf("decode %s: %v", item.path, err)
		}
		if decoded.Width != item.size || decoded.Height != item.size {
			t.Fatalf("%s dimensions=%dx%d, want %dx%d", item.path, decoded.Width, decoded.Height, item.size, item.size)
		}
	}
}
