package web

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"harness/internal/capturing"
)

func batchVector(t *testing.T, index int) map[string]any {
	t.Helper()
	raw, err := os.ReadFile("../../docs/capture-batch-v1-vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Batches []struct {
			Batch map[string]any `json:"batch"`
			CSV   string         `json:"csv"`
		} `json:"batches"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	return v.Batches[index].Batch
}

// Item 379 checks 1-4, folder kind: the PC defines a route for its paired phone, the phone
// delivers a reviewed batch and gets one durable receipt; a replay, a lost acknowledgement, a
// changed batch under the same revision and a corrected revision each get their own answer.
func TestReviewedBatchToAFolderRouteWithReceipts379(t *testing.T) {
	f := newPhoneAccessFixture(t)
	folder := t.TempDir()
	if refused := f.local(map[string]any{"action": "add_route", "name": "Receiving", "path": filepath.Join(f.server.profileRoot()), "formats": []string{"csv"}}, http.StatusBadRequest); !strings.Contains(refused["error"].(string), "protected") {
		t.Fatalf("a route into protected data was accepted: %v", refused)
	}
	added := f.local(map[string]any{"action": "add_route", "name": "Receiving", "path": folder, "formats": []string{"csv", "json"}}, http.StatusOK)
	routes := added["routes"].([]any)
	if len(routes) != 1 {
		t.Fatalf("routes after add: %v", routes)
	}
	route := routes[0].(map[string]any)["id"].(string)
	offered := f.request("capture.routes", map[string]any{}, 200)["routes"].([]any)
	if len(offered) != 1 || offered[0].(map[string]any)["name"] != "Receiving" || offered[0].(map[string]any)["folder"] != nil {
		t.Fatalf("the phone sees %v", offered)
	}

	batch := batchVector(t, 0)
	saved := f.request("capture.batch.deliver", map[string]any{"route": route, "format": "csv", "batch": batch}, 200)
	receipt := saved["receipt"].(map[string]any)
	if saved["outcome"] != "saved" || receipt["status"] != "confirmed" || receipt["rows"].(map[string]any)["accepted"] != float64(3) || receipt["local"] != "saved" || receipt["cloud"] != "not_tracked" {
		t.Fatalf("receipt %v", saved)
	}
	name := receipt["file"].(map[string]any)["name"].(string)
	written, err := os.ReadFile(filepath.Join(folder, name))
	if err != nil || !strings.Contains(string(written), "00451,Northwind Supply,'=SUM(A1),-2.50,,r3,d1,2") {
		t.Fatalf("file %s: %q %v", name, written, err)
	}
	// the same delivery again, and after its receipt was lost: one file, the same answer
	if again := f.request("capture.batch.deliver", map[string]any{"route": route, "format": "csv", "batch": batch}, 200); again["outcome"] != "duplicate" {
		t.Fatalf("replay %v", again)
	}
	receipts := capturing.BatchFolder(f.server.profileRoot(), "fixture-phone", batch["batch_id"].(string))
	os.RemoveAll(receipts)
	if lost := f.request("capture.batch.deliver", map[string]any{"route": route, "format": "csv", "batch": batch}, 200); lost["receipt"].(map[string]any)["file"].(map[string]any)["name"] != name {
		t.Fatalf("a lost acknowledgement wrote another file: %v", lost)
	}
	if entries, _ := os.ReadDir(folder); len(entries) != 1 {
		t.Fatalf("folder holds %d entries", len(entries))
	}
	status := f.request("capture.batch.status", map[string]any{"batch_id": batch["batch_id"], "revision": 1, "route": route, "format": "csv"}, 200)
	if status["status"] != "confirmed" {
		t.Fatalf("status %v", status)
	}
	// changed content under the same revision is refused; a corrected revision asks first
	rows := batch["rows"].([]any)
	rows[0].(map[string]any)["values"].(map[string]any)["qty"] = "13"
	if changed := f.request("capture.batch.deliver", map[string]any{"route": route, "format": "csv", "batch": batch}, 409); changed["error"] != "capture_batch_changed" {
		t.Fatalf("changed %v", changed)
	}
	batch["revision"] = 2
	if ask := f.request("capture.batch.deliver", map[string]any{"route": route, "format": "csv", "batch": batch}, 409); ask["error"] != "capture_batch_confirm" {
		t.Fatalf("corrected %v", ask)
	}
	second := f.request("capture.batch.deliver", map[string]any{"route": route, "format": "csv", "batch": batch, "confirm_resubmit": true}, 200)
	if second["receipt"].(map[string]any)["file"].(map[string]any)["name"] == name {
		t.Fatal("the corrected revision overwrote the first file")
	}
	// JSON is the reviewed record itself; a format the route does not offer is refused
	f.request("capture.batch.deliver", map[string]any{"route": route, "format": "json", "batch": batchVector(t, 1)}, 200)
	f.request("capture.batch.deliver", map[string]any{"route": route, "format": "xlsx", "batch": batchVector(t, 1)}, 404)
	// invalid batches never reach the folder
	bad := batchVector(t, 1)
	bad["rows"].([]any)[0].(map[string]any)["values"].(map[string]any)["qty"] = "forty"
	if invalid := f.request("capture.batch.deliver", map[string]any{"route": route, "format": "csv", "batch": bad}, 400); invalid["error"] != "capture_batch_invalid" {
		t.Fatalf("invalid %v", invalid)
	}
	// another phone sees and reaches nothing; a removed route or a removed folder ends delivery
	f.server.phone.Access.SetPeer("other-phone")
	if got := f.server.captures.RoutesFor("other-phone"); len(got) != 0 {
		t.Fatalf("another pairing sees %v", got)
	}
	f.server.phone.Access.SetPeer("fixture-phone")
	os.RemoveAll(folder)
	if gone := f.request("capture.batch.deliver", map[string]any{"route": route, "format": "csv", "batch": batchVector(t, 1)}, 409); gone["error"] != "capture_route_unavailable" {
		t.Fatalf("missing folder %v", gone)
	}
	f.local(map[string]any{"action": "remove_route", "id": route}, http.StatusOK)
	f.request("capture.batch.deliver", map[string]any{"route": route, "format": "csv", "batch": batchVector(t, 1)}, 404)
}
