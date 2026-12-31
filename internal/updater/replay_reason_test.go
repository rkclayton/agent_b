package updater

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestReplayInstallCause(t *testing.T) {
	root := t.TempDir()
	RecordAttempt(root, "update", "copy", "1.0.0", "1.1.0", "failed", "access is denied private detail", time.Now())
	if !ReplayAttempts(root, func(kind, at string, data map[string]any, ack func()) bool {
		if kind != "install.result" || data["stage"] != "copy" || data["failure_class"] != "access" || len(data) != 7 {
			t.Fatal(kind, data)
		}
		t.Log(kind, data)
		ack()
		return true
	}) {
		t.Fatal("no install result")
	}
}
func TestUnansweredOfferIsNotAStall(t *testing.T) {
	root := t.TempDir()
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"tag_name": "v1.5.0", "assets": []map[string]string{{"name": manifestName, "browser_download_url": server.URL + "/release.json"}, {"name": setupName, "browser_download_url": server.URL + "/setup"}}})
	}))
	defer server.Close()
	m := New(Options{CurrentVersion: "v1.4.0", DataRoot: root, LatestURL: server.URL + "/latest", Client: server.Client()})
	for range 2 {
		if err := m.Check(t.Context()); err != nil || !m.State().Available {
			t.Fatal(m.State(), err)
		}
	}
	m.Close()
	ReplayAttempts(root, func(kind, at string, data map[string]any, ack func()) bool {
		t.Fatalf("unexpected %s %v", kind, data)
		return false
	})
}
