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
	"sync"
	"testing"

	"harness/internal/chats"
	"harness/internal/cron"
	"harness/internal/events"
	"harness/internal/session"
)

func TestPairedChatFoldersFollowTheDesktopTree37x(t *testing.T) {
	var vectors struct {
		Version int
		Cases   []struct {
			Name     string
			Given    string
			Request  json.RawMessage
			Response struct {
				Status int
				Error  string
				Folder *string
			}
		}
	}
	data, err := os.ReadFile(filepath.Join("..", "appmessage", "testdata", "chat-folders-v1.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &vectors); err != nil || vectors.Version != 1 || len(vectors.Cases) == 0 {
		t.Fatalf("invalid folder vectors: %v", err)
	}
	server, registry, writers, _, _, _ := consoleServer(t)
	defer writers.Close()
	server.bus.SetSink(nil)
	server.bus.SetDurableSink(writers.WriteRecord, server.projector.Apply, server.projector.MarkStale)
	server.phone.Access.SetPeer("fixture-phone")
	manager := cron.New(t.TempDir(), nil, nil)
	server.SetSchedules(manager)
	for _, body := range []string{`{"action":"add","name":"Work"}`, `{"action":"add","name":"Later"}`} {
		recorder := httptest.NewRecorder()
		server.chatTree(recorder, httptest.NewRequest(http.MethodPost, "/api/chats/tree", strings.NewReader(body)))
		if recorder.Code != http.StatusOK {
			t.Fatalf("desktop folder creation failed: %s", recorder.Body)
		}
	}

	devices := []*recordingDevice{{}, {}}
	ctx, cancel := context.WithCancel(t.Context())
	var streamed sync.WaitGroup
	defer func() { cancel(); streamed.Wait() }()
	for _, device := range devices {
		streamed.Add(1)
		go func() { defer streamed.Done(); server.streamUnitsToDevice(ctx, device) }()
		device.waitFor(t, "initial paired list", func(unit map[string]any) bool {
			event, _ := unit["data"].(map[string]any)
			return unit["kind"] == "event" && event["type"] == "chat.list.snapshot"
		})
	}

	desktopFolder := func(t *testing.T, id string) string {
		t.Helper()
		recorder := httptest.NewRecorder()
		server.chatTree(recorder, httptest.NewRequest(http.MethodGet, "/api/chats/tree", nil))
		var tree struct{ Chats []struct{ ID, Folder string } }
		if err := json.Unmarshal(recorder.Body.Bytes(), &tree); recorder.Code != http.StatusOK || err != nil {
			t.Fatalf("desktop chat tree failed: %d %v", recorder.Code, err)
		}
		for _, chat := range tree.Chats {
			if chat.ID == id {
				return chat.Folder
			}
		}
		t.Fatalf("desktop list has no chat %s", id)
		return ""
	}
	waitListEvent := func(t *testing.T, kind, id, folder string) {
		t.Helper()
		for _, device := range devices {
			device.waitFor(t, kind+" folder "+folder, func(unit map[string]any) bool {
				event, _ := unit["data"].(map[string]any)
				payload, _ := event["data"].(map[string]any)
				if unit["kind"] != "event" || event["type"] != events.ChatListPatch || payload["operation"] != kind {
					return false
				}
				if kind == "upsert" {
					row, _ := payload["session"].(map[string]any)
					return row["id"] == id && row["folder"] == folder
				}
				return payload["session_id"] == id && payload["folder"] == folder
			})
		}
	}

	var created *session.Session
	var owner cron.ChatRef
	var storedOwner cron.ChatRef
	for _, vector := range vectors.Cases {
		t.Run(vector.Name, func(t *testing.T) {
			count := len(registry.List())
			var beforeFolder, id string
			if created != nil {
				id = created.ID
				beforeFolder = desktopFolder(t, id)
			}
			if id == "" && strings.Contains(string(vector.Request), "$chat") {
				t.Fatal("the create-in-folder fixture did not produce a chat")
			}
			request := []byte(strings.ReplaceAll(string(vector.Request), "$chat", id))
			peer := "fixture-phone"
			if vector.Given == "different-pairing" {
				peer = "other-fixture-phone"
			}
			if vector.Given == "chat-running" {
				idle := created.Snapshot().Run
				run := idle
				run.Status = "running"
				created.SetRun(run)
				defer created.SetRun(idle)
			}
			var response appResponseUnit
			if vector.Given == "filesystem-error" {
				recorder := httptest.NewRecorder()
				writePairedChatMoveError(recorder, errors.New("fixture filesystem failure"))
				response.Status, response.Body = recorder.Code, recorder.Body.Bytes()
			} else {
				if err := json.Unmarshal(server.DispatchAppMessage(peer, request), &response); err != nil {
					t.Fatal(err)
				}
			}
			var payload struct {
				Session   struct{ ID string }
				SessionID string `json:"session_id"`
				Folder    string
				Error     string
			}
			if err := json.Unmarshal(response.Body, &payload); err != nil || response.Status != vector.Response.Status || payload.Error != vector.Response.Error {
				t.Fatalf("response = %d %s, want %d %q: %v", response.Status, response.Body, vector.Response.Status, vector.Response.Error, err)
			}
			if response.Status >= 400 {
				if len(registry.List()) != count || (id != "" && desktopFolder(t, id) != beforeFolder) {
					t.Fatal("a refusal changed the chat list")
				}
				return
			}
			folder := *vector.Response.Folder
			if payload.Session.ID != "" {
				if folder == "" {
					item, found := registry.Get(payload.Session.ID)
					if !found {
						t.Fatal("legacy root chat missing")
					}
					path, _ := item.WorkspaceLocation()
					if server.chats.RelativePath(filepath.Dir(path)) != folder {
						t.Fatal("legacy creation moved away from the root")
					}
					return
				}
				if desktopFolder(t, payload.Session.ID) != folder {
					t.Fatalf("desktop list did not create the chat in %q", folder)
				}
				var found bool
				created, found = registry.Get(payload.Session.ID)
				if !found {
					t.Fatal("new chat missing from registry")
				}
				owner = chats.ScheduleOwner(created)
				if _, err := manager.Apply(t.Context(), cron.Args{Action: "create", Schedule: "daily at 12:00", Prompt: "fixture", Owner: &owner}); err != nil {
					t.Fatal(err)
				}
				storedOwner = *manager.Views()[0].Owner
				waitListEvent(t, "upsert", created.ID, folder)
				return
			}
			if payload.SessionID != id || payload.Folder != folder || desktopFolder(t, id) != folder {
				t.Fatalf("move response or desktop folder differs: %s", response.Body)
			}
			workspace, scratch := created.WorkspaceLocation()
			if !scratch || server.chats.RelativePath(filepath.Dir(workspace)) != folder {
				t.Fatalf("managed workspace did not follow the chat to %q", folder)
			}
			if jobs := manager.Views(); len(jobs) != 1 || jobs[0].Owner == nil || *jobs[0].Owner != storedOwner || chats.ScheduleOwner(created) != owner {
				t.Fatal("moving a chat changed its schedule owner")
			}
			waitListEvent(t, "move", id, folder)
			if err := json.Unmarshal(server.DispatchAppMessage(peer, request), &response); err != nil || response.Status != http.StatusOK {
				t.Fatalf("idempotent move retry failed: %d %v", response.Status, err)
			}
		})
	}
}
