package memory

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"harness/internal/config"
)

func TestFullFactLayerAndRetriedCorrection(t *testing.T) {
	root := t.TempDir()
	cfg := config.Defaults(root)
	store := New(root, func() config.Config { return cfg }, nil)
	path := store.SharedPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	revision := Revision{Date: "2026-11-28T12:00:00Z", Text: strings.Repeat("x", maxFactBytes)}
	lines := make([]string, maxFactsPerLayer)
	for index := range lines {
		id := fmt.Sprintf("fixture-%d", index)
		history := make([]Revision, maxFactRevisions)
		for i := range history {
			history[i] = revision
		}
		lines[index] = encodeFact(formatNote("Current "+id, Write{Scope: "user"}), factRecord{ID: id, Subject: "Gateway", Key: id, History: history})
	}
	body := strings.Join(lines, "\n") + "\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	write := Write{Reference: memoryReference(path, "fixture-0"), Scope: "user", Note: "Updated gateway"}
	var threads sync.WaitGroup
	for i := 0; i < 3; i++ {
		threads.Add(1)
		go func() {
			defer threads.Done()
			if _, err := store.WriteNote(path, write); err != nil {
				t.Error(err)
			}
		}()
	}
	threads.Wait()
	facts, err := store.Facts("agent_b", "", true)
	if err != nil || len(facts) != maxFactsPerLayer {
		t.Fatalf("facts=%d err=%v", len(facts), err)
	}
	fact := facts[len(facts)-1]
	if fact.Reference != write.Reference || fact.Text != write.Note || len(fact.History) != maxFactRevisions || fact.History[len(fact.History)-1].Text != "Current fixture-0" {
		t.Fatal("retry changed the reference, added a revision or lost its previous value")
	}
	if _, err := store.WriteNote(path, Write{Subject: "Gateway", Fact: "Overflow", Note: "Out of bounds", Scope: "user"}); err == nil {
		t.Fatal("a fact escaped the layer bound")
	}
	t.Logf("full layer: %d facts, %d bytes before correction, %s for three serialized updates and reload", len(facts), len(body), time.Since(started))
}
