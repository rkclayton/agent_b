package web

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"

	"harness/internal/phoneaccess"
)

func b64(text string) string { return base64.RawURLEncoding.EncodeToString([]byte(text)) }

// Item 3bx: a phone that sends two uploads at once (captures it held while the PC was away)
// gets both; a part whose answer was lost is told where the PC is and resumes there; and no
// more than phoneUploadsPerPairing are open at once.
func TestUploadsFromOnePhoneRunSideBySideAndResume3bx(t *testing.T) {
	f := newPhoneAccessFixture(t)
	item, err := f.server.registry.Create("Pocket", f.server.ConfigSnapshot().DefaultAgentID(), "")
	if err != nil {
		t.Fatal(err)
	}
	const route = "chat.attachment.upload"
	part := func(name string, offset int, transfer, content string, status int) map[string]any {
		t.Helper()
		body := map[string]any{"session_id": item.ID, "name": name, "bytes": 7, "offset": offset, "content": b64(content)}
		if transfer != "" {
			body["transfer"] = transfer
		}
		return f.request(route, body, status)
	}
	first := part("first.txt", 0, "", "fi", 202)
	second := part("second.txt", 0, "", "fi", 202)
	if first["transfer"] == second["transfer"] {
		t.Fatal("two uploads shared one transfer")
	}
	part("first.txt", 2, first["transfer"].(string), "xt", 202)
	// the answer to that part was lost: the phone sends it again under a new request id
	lost := part("first.txt", 2, first["transfer"].(string), "xt", 409)
	if lost["next"] != float64(4) || lost["transfer"] != first["transfer"] {
		t.Fatalf("a part out of place did not say where the PC is: %v", lost)
	}
	part("first.txt", 4, first["transfer"].(string), "ure", 200)
	part("second.txt", 2, second["transfer"].(string), "xtu", 202)
	part("second.txt", 5, second["transfer"].(string), "re", 200)

	open := []string{}
	for range phoneaccess.UploadsPerPairing {
		open = append(open, part("held.txt", 0, "", "fi", 202)["transfer"].(string))
	}
	if busy := part("held.txt", 0, "", "fi", 409); busy["error"] != "file transfer busy" {
		t.Fatalf("over the bound: %v", busy)
	}
	part("held.txt", 2, open[0], "xture", 200)
	part("held.txt", 0, "", "fi", 202) // a finished one frees its place
}

// Item 3bx: a Files send the phone gave up (its transfer id lost) no longer refuses the next
// send for five minutes, and a repeated part is told where the PC is.
func TestAnAbandonedFilesSendDoesNotBlockTheNext3bx(t *testing.T) {
	f := newPhoneAccessFixture(t)
	root := t.TempDir()
	folderID := f.folder(root)
	const route = "phone.file.send"
	f.request(route, map[string]any{"folder": folderID, "name": "abandoned.txt", "bytes": 8, "offset": 0, "content": b64("half")}, 202)
	f.request(route, map[string]any{"folder": folderID, "name": "next.txt", "bytes": 4, "offset": 0, "content": b64("data")}, 200)
	if got, _ := os.ReadFile(filepath.Join(root, "next.txt")); string(got) != "data" {
		t.Fatalf("the next send was not written: %q", got)
	}
	if _, err := os.Stat(filepath.Join(root, "abandoned.txt")); !os.IsNotExist(err) {
		t.Fatal("the abandoned send was published")
	}
	begun := f.request(route, map[string]any{"folder": folderID, "name": "resumed.txt", "bytes": 8, "offset": 0, "content": b64("resu")}, 202)
	again := f.request(route, map[string]any{"folder": folderID, "name": "resumed.txt", "bytes": 8, "offset": 0, "transfer": begun["transfer"], "content": b64("resu")}, 409)
	if again["next"] != float64(4) || again["transfer"] != begun["transfer"] {
		t.Fatalf("a repeated part was not told where the PC is: %v", again)
	}
	f.request(route, map[string]any{"folder": folderID, "name": "resumed.txt", "bytes": 8, "offset": 4, "transfer": begun["transfer"], "content": b64("med!")}, 200)
	if got, _ := os.ReadFile(filepath.Join(root, "resumed.txt")); string(got) != "resumed!" {
		t.Fatalf("resumed file %q", got)
	}
}
