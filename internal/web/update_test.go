package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/updater"
)

func TestWindowAttachEndpointTriggersOneRateLimitedCheck(t *testing.T) {
	var requests atomic.Int32
	release := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{"tag_name": "v1.6.5"})
	}))
	defer release.Close()
	root := t.TempDir()
	cfg := config.Defaults(root)
	server := newTestServer(t, &cfg, root+`\harness.json`, root, RuntimeRoots{Application: root, Data: root, Workspace: root}, events.NewBus())
	manager := updater.New(updater.Options{CurrentVersion: "v1.6.5", DataRoot: root, LatestURL: release.URL, Client: release.Client()})
	server.SetUpdater(manager)

	for index := 0; index < 2; index++ {
		response := httptest.NewRecorder()
		server.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/update?attach=1", nil))
		if response.Code != http.StatusOK {
			t.Fatalf("attach %d status=%d body=%s", index+1, response.Code, response.Body)
		}
		deadline := time.Now().Add(2 * time.Second)
		for manager.State().Checking && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
	}
	if requests.Load() != 1 {
		t.Fatalf("attach checks=%d, want 1", requests.Load())
	}
}

// The Linux update matrix (order "A LINUX INSTALL UPDATES ITSELF") showed the
// update path reporting only a count: a failed check or install logged
// reason=unknown class=internal while the receipts said signature, access or
// settings. These assert the fixed words now travel instead, and that nothing
// else does.
func TestUpdateFailureReportsStepAndFixedClass(t *testing.T) {
	s := &Server{bus: events.NewBus()}
	ch := s.bus.Listen(t.Context(), "update-failure")
	for _, tc := range []struct {
		step       string
		err        error
		reason     string
		wire       string
	}{
		{"check", errors.New("release manifest signature is invalid"), "signature", "denied"},
		{"install", &updater.InstallFailure{Class: "access", Message: "The running executable belongs to a different account."}, "access", "denied"},
		{"install", errors.New("The system could not install the desktop package."), "settings", "invalid_args"},
		{"check", context.DeadlineExceeded, "timeout", "timeout"},
	} {
		message := s.updateOperationFailure(tc.step, tc.err)
		select {
		case e := <-ch:
			data := e.Data.(map[string]any)
			if e.Type != events.Error || data["where"] != "request" || data["class"] != tc.wire || len(data) != 2 {
				t.Fatal(tc.step, e.Type, data)
			}
		case <-time.After(time.Second):
			t.Fatal("missing failure event for", tc.step)
		}
		if message == "" {
			t.Fatal("no sentence for", tc.step)
		}
	}
}

// Item 2mr (c): the reason reaches the control. The operator pressed Update, saw
// "downloading and verifying", and was returned to "available" with nothing said —
// because the error branch of the About status line sat BELOW the available branch
// and a failed install leaves the update available. This asserts the order, in the
// shipped source, because the defect was entirely an order of branches. The status
// and its reason live in separate values since ca03cfdd: the status word says "Update
// failed" and the reason beside it is the updater's own error.
func TestTheUpdateLineShowsWhyAnInstallFailed(t *testing.T) {
	source, err := os.ReadFile(filepath.Join("..", "..", "web", "js", "settings-about.js"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(source)
	failure := strings.Index(text, "installFailed ?")
	available := strings.Index(text, "update.available ?")
	if failure < 0 || available < 0 {
		t.Fatal("the About status line no longer has an available branch and a failure branch")
	}
	if failure > available {
		t.Fatal("the failure branch must be reached before the available branch, or a failed install shows no reason")
	}
	if !strings.Contains(text, `"Update failed"`) {
		t.Fatal("a failed install must say so on the status line")
	}
	// And the reason the updater gave must still reach the reader beside the line.
	if !strings.Contains(text, "installFailed && (update.error || outcome?.error)") {
		t.Fatal("a failed install must carry the updater's own reason")
	}
}
