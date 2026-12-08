package web

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

// Item 35c check 5: what a helper wrote — applied in place, or kept aside under
// helper-files — is in the chat's own folder, and deleting the chat removes it with the
// chat's other files.
func TestDeletingAChatRemovesItsHelpersFiles35c(t *testing.T) {
	server, registry, writers, _, _, _ := consoleServer(t)
	defer writers.Close()
	item, err := registry.Create("helpers wrote here", "coder", "")
	if err != nil {
		t.Fatal(err)
	}
	applied := filepath.Join(item.Workspace, "week.json")
	aside := filepath.Join(item.Workspace, "helper-files", "helper-1", "week.json")
	for _, path := range []string{applied, aside} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(`{"rows":7}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	response := deleteConsole(t, server, "/api/sessions/"+item.ID)
	if response.Code != http.StatusOK {
		t.Fatalf("delete: %d %s", response.Code, response.Body.String())
	}
	for _, path := range []string{applied, aside} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("%s survived the chat: %v", path, err)
		}
	}
}
