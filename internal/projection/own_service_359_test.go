package projection

import "testing"

// Item 359: a reopened chat agrees with the live one — a reply recorded as from his own saved
// service does not mark it; the same reply without that word, as before, does.
func TestAReopenedChatKeepsHisOwnServiceUnmarked359(t *testing.T) {
	own := map[string]any{"name": "call_service", "ok": true, "untrusted": false, "status": 200, "own_service": true}
	other := map[string]any{"name": "call_service", "ok": true, "untrusted": false, "status": 200}
	if exposedToolResult(own) {
		t.Fatal("a reply from his own service marked the reopened chat")
	}
	if !exposedToolResult(other) {
		t.Fatal("a reply from a service he did not save no longer marks the chat")
	}
	for _, data := range []map[string]any{{"name": "fetch_url", "ok": true, "untrusted": true}, {"name": "web_search", "ok": true, "untrusted": true}, {"name": "read_file", "ok": true, "untrusted": true}} {
		if !exposedToolResult(data) {
			t.Fatalf("%v no longer marks the chat", data["name"])
		}
	}
}
