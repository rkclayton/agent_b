package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/projection"
	"harness/internal/session"
	"harness/internal/workspace"
)

func TestRetainedDisplayDoesNotOpenOperationalChats(t *testing.T) {
	for _, size := range []int{10, 120} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			root := t.TempDir()
			writers, err := events.NewWriters(filepath.Join(root, "logs"))
			if err != nil {
				t.Fatal(err)
			}
			defer writers.Close()
			selected := filepath.Join(root, "selected")
			reference := filepath.Join(root, "unavailable-reference")
			connection := config.Connection{ID: "fixture-model", Context: config.Context{NCtx: 32768}}
			settings := config.Config{Agents: []config.Agent{{Name: "Fixture", B: connection.ID}}}
			for index := 1; index <= size; index++ {
				id := fmt.Sprintf("s%d", index)
				path := filepath.Join(writers.ChatDir(), id+".jsonl")
				saved := session.Snapshot{ID: id, AgentID: "fixture", ConnectionID: connection.ID, CreatedAt: time.Unix(int64(index), 0).UTC().Format(time.RFC3339Nano), WorkspaceDir: selected, Runnable: true, Run: session.RunState{Status: "idle"}, ProjectRoots: []string{selected, reference}, ProjectContent: "legacy reference context"}
				seed := events.New(events.SessionCreated, id, "", map[string]any{"session": saved, "workspace_dir": selected})
				message := events.New(events.MessageAppended, id, "", map[string]any{"message": events.Message{ID: fmt.Sprintf("u%d", index), Role: "user", Content: "Retained fixture"}})
				file, err := os.Create(path)
				if err != nil {
					t.Fatal(err)
				}
				encoder := json.NewEncoder(file)
				if err := encoder.Encode(seed); err != nil {
					t.Fatal(err)
				}
				if err := encoder.Encode(message); err != nil {
					t.Fatal(err)
				}
				if err := file.Close(); err != nil {
					t.Fatal(err)
				}
				if size == 10 {
					// Seed a warm cache, including the lightweight list row.
					view, _, err := readRetainedProjection(writers.ProjectionCacheDir(), projection.NewCache(), path)
					if err != nil {
						t.Fatal(err)
					}
					if err := writeRetainedList(writers, view); err != nil {
						t.Fatal(err)
					}
				}
			}
			bus, projector := events.NewBus(), projection.NewStore()
			registry := session.NewRegistry(bus, writers, func(string) (*config.Connection, bool) { return &connection, true }, 1, func() config.Config { return settings })
			registry.SetWorkspaceManager(workspace.New(root, nil))
			registry.SetMemoryLoader(func(context.Context, string, string) (string, string, error) {
				t.Error("display loaded project memory")
				return "", "", nil
			})
			started := time.Now()
			restored, _, err := restoreRetainedChats(writers, registry, bus, 0, projector)
			if err != nil || len(restored) != 0 {
				t.Fatalf("operational restores=%d err=%v", len(restored), err)
			}
			list := projector.CurrentList("-")
			t.Logf("first list, %d chats: %s", len(list), time.Since(started))
			if len(list) != size || len(writers.SessionCursors()) != 0 {
				t.Fatal("startup did not leave the idle chats deferred")
			}
			if row := list["s1"]; row.LastSaid != "Retained fixture" || len(row.Chat) != 0 {
				t.Fatal("the deferred list did not retain the final line independently of its transcript")
			}
			for _, id := range []string{fmt.Sprintf("s%d", size), "s1"} {
				started := time.Now()
				view, ok, err := projector.OpenDeferred(id)
				if err != nil || !ok || view.WorkspaceDir != selected || len(view.Chat) != 1 || len(view.ProjectRoots) != 0 || view.ProjectContent != "" {
					t.Fatalf("%s: found=%t err=%v rows=%d roots=%d", id, ok, err, len(view.Chat), len(view.ProjectRoots))
				}
				t.Logf("selected transcript: %s", time.Since(started))
			}
			if len(registry.List()) != 0 || len(writers.SessionCursors()) != 0 {
				t.Fatal("opening a transcript created an operational session")
			}
			warm := projection.NewStore()
			registry = session.NewRegistry(bus, writers, func(string) (*config.Connection, bool) { return &connection, true }, 1, func() config.Config { return settings })
			started = time.Now()
			if restored, _, err := restoreRetainedChats(writers, registry, bus, 0, warm); err != nil || len(restored) != 0 {
				t.Fatalf("warm startup restores=%d err=%v", len(restored), err)
			}
			if list := warm.CurrentList("-"); len(list) != size || list["s1"].LastSaid != "Retained fixture" {
				t.Fatalf("warm startup returned %d of %d rows or lost the final line", len(list), size)
			}
			t.Logf("warm first list, %d chats: %s", size, time.Since(started))
			started = time.Now()
			if view, ok, err := warm.OpenDeferred("s1"); err != nil || !ok || len(view.Chat) != 1 || view.WorkspaceDir != selected {
				t.Fatalf("warm selected transcript: found=%t rows=%d err=%v", ok, len(view.Chat), err)
			}
			t.Logf("warm selected transcript: %s", time.Since(started))
		})
	}
}
