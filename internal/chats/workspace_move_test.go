package chats

import (
	"os"
	"strings"
	"testing"
)

func TestWorkspaceMoveReportsPartialFailure736(t *testing.T) {
	source, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	target, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	for _, name := range []string{"a.txt", "b.txt", "c.txt"} {
		if err := source.WriteFile(name, []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := describeWorkspaceMove(source, target)
	if err != nil {
		t.Fatal(err)
	}
	if err := target.WriteFile("b.txt", []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}
	locations, err := applyWorkspaceMove(source, target, entries)
	if err == nil || !strings.Contains(err.Error(), "b.txt") || len(locations) != 3 ||
		!strings.Contains(locations[0], target.Name()) || !strings.Contains(locations[1], source.Name()) || !strings.Contains(locations[2], source.Name()) {
		t.Fatalf("locations %q, error %v", locations, err)
	}
	data, err := target.ReadFile("b.txt")
	if err != nil || string(data) != "existing" {
		t.Fatalf("destination collision: %q %v", data, err)
	}
}
