package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"harness/internal/chatstore"
	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/memory"
	"harness/internal/session"
	"harness/internal/stats"
)

func TestAgentRemovalInventoryAndChoices367(t *testing.T) {
	for _, mode := range []string{"keep", "own", "shared", "running", "stale", "locked", "phone"} {
		t.Run(mode, func(t *testing.T) {
			f := newAgentConnectionFixture(t, "http://127.0.0.1:1", "http://127.0.0.1:1")
			s := f.server
			s.writers = f.writers
			root := s.roots.Data
			s.mu.Lock()
			s.cfg.Agents = append([]config.Agent{{Name: "agent_b", B: "old"}}, s.cfg.Agents...)
			s.cfg.Agents = append(s.cfg.Agents, config.Agent{Name: "Other", OwnerID: config.NewAgentOwnerID()})
			s.cfg.Agents[0].OwnerID = config.NewAgentOwnerID()
			owner, other := s.cfg.Agents[1].OwnerID, s.cfg.Agents[2].OwnerID
			s.cfg.Memory.Dir = filepath.Join(root, "memory")
			s.cfg.Agents[1].Skills = map[string]config.SkillSetting{"sample": {Enabled: true}}
			s.mu.Unlock()
			m := memory.New(root, s.ConfigSnapshot, nil)
			s.memoryState = m
			s.statsState = stats.New(root, f.registry, s.bus)
			if err := s.statsState.Clear(owner); err != nil {
				t.Fatal(err)
			}
			notePath := m.AgentPath("coder")
			for _, path := range []string{m.SharedPath(), m.AgentPath("other"), notePath} {
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.MkdirAll(m.Dir(), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(m.AgentPath("coder"), []byte("- first\n- second\n- third\n"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(m.SharedPath(), []byte("shared fixture"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(m.AgentPath("other"), []byte("other fixture"), 0600); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"first", "second"} {
				if _, err := m.SaveRecord("coder", name, "fixture", "", false); err != nil {
					t.Fatal(err)
				}
			}
			ids := []string{f.session.ID}
			for i := 1; i < 6; i++ {
				item, err := f.registry.Create(fmt.Sprintf("Fixture %d", i), "coder", root)
				if err != nil {
					t.Fatal(err)
				}
				ids = append(ids, item.ID)
				if i == 2 {
					store := chatstore.New(f.writers.ChatDir())
					if _, err := store.Create(item.ID, "Archived fixture", item.CreatedAt); err != nil {
						t.Fatal(err)
					}
					if err := store.SetArchived(item.ID, true); err != nil {
						t.Fatal(err)
					}
					if err := f.registry.Archive(item.ID); err != nil {
						t.Fatal(err)
					}
				}
				if i >= 4 {
					if err := f.writers.Write(events.New(events.SessionUpdated, item.ID, "", map[string]string{"agent_id": "other", "owner_id": other})); err != nil {
						t.Fatal(err)
					}
				}
			}
			if mode == "running" {
				f.session.SetRun(session.RunState{Status: "running", RunID: "r1"})
			}
			if mode == "locked" {
				if runtime.GOOS != "windows" {
					t.Skip("Windows file sharing")
				}
				held, err := os.Open(m.AgentPath("coder"))
				if err != nil {
					t.Fatal(err)
				}
				defer held.Close()
			}
			if mode == "phone" {
				live := newPhoneStreamState()
				live.begin(f.session.ID)
				s.broker = &BrokerClient{openChat: live}
			}
			post := func(body any) *httptest.ResponseRecorder {
				raw, _ := json.Marshal(body)
				resp := httptest.NewRecorder()
				s.agentsEndpoint(resp, httptest.NewRequest(http.MethodPost, "/api/agents", bytes.NewReader(raw)))
				return resp
			}
			resp := post(map[string]any{"action": "delete-preview", "id": "coder"})
			var preview agentRemoval
			if resp.Code != 200 || json.Unmarshal(resp.Body.Bytes(), &preview) != nil {
				t.Fatal(resp.Code, resp.Body.String())
			}
			if preview.Notes != 3 || preview.Records != 2 || preview.Own != 4 || preview.Shared != 2 || !preview.Stats || preview.Skills != 1 {
				t.Fatalf("counts %+v", preview)
			}
			if mode == "stale" {
				if _, err := m.SaveRecord("coder", "new", "fixture", "", false); err != nil {
					t.Fatal(err)
				}
			}
			resp = post(map[string]any{"action": "delete", "id": "coder", "preview": preview.Token, "remove_data": mode != "keep", "shared_chats": mode == "shared"})
			if mode == "stale" {
				if resp.Code != 409 {
					t.Fatal(resp.Code, resp.Body.String())
				}
				return
			}
			if resp.Code != 200 {
				t.Fatal(resp.Code, resp.Body.String())
			}
			if mode == "locked" && !strings.Contains(resp.Body.String(), "removal incomplete") {
				t.Fatal("missing partial removal result")
			}
			if mode == "phone" && !strings.Contains(resp.Body.String(), "open on paired phone") {
				t.Fatal("missing open phone result")
			}
			if mode == "running" && !strings.Contains(resp.Body.String(), "running") {
				t.Fatal("missing running result")
			}
			if _, ok := s.ConfigSnapshot().Agent("coder"); ok {
				t.Fatal("agent remained")
			}
			for i, id := range ids {
				_, err := os.Stat(filepath.Join(f.writers.ChatDir(), id+".jsonl"))
				want := mode == "keep" || i >= 4 && mode != "shared" || (mode == "running" || mode == "phone") && i == 0
				if (err == nil) != want {
					t.Fatalf("chat %d remains=%v want=%v: %s", i, err == nil, want, resp.Body.String())
				}
			}
			hasStats, err := s.statsState.HasLedger(owner)
			if err != nil || hasStats != (mode == "keep") {
				t.Fatal("unexpected retained statistics")
			}
			saved, err := filepath.Glob(filepath.Join(root, "kept-agent-skills", owner, "*.json"))
			if err != nil || (len(saved) > 0) != (mode == "keep") {
				t.Fatal("unexpected retained skills")
			}
			notes, err := os.ReadFile(notePath)
			records, globErr := filepath.Glob(filepath.Join(filepath.Dir(notePath), "records", "*.txt"))
			if globErr != nil {
				t.Fatal(globErr)
			}
			if mode == "keep" || mode == "locked" {
				if err != nil || string(notes) != "- first\n- second\n- third\n" || len(records) != 2 {
					t.Fatal("kept data changed", err, len(records))
				}
			} else if !os.IsNotExist(err) || len(records) != 0 {
				t.Fatal("removed data remained", err, len(records))
			}
			for path, want := range map[string]string{m.SharedPath(): "shared fixture", m.AgentPath("other"): "other fixture"} {
				raw, err := os.ReadFile(path)
				if err != nil || string(raw) != want {
					t.Fatal("unrelated memory changed")
				}
			}
		})
	}
}

func TestReusedNameCannotDeleteOldOrAmbiguousChats367(t *testing.T) {
	f := newAgentConnectionFixture(t, "http://127.0.0.1:1", "http://127.0.0.1:1")
	s := f.server
	s.writers = f.writers
	s.mu.Lock()
	s.cfg.Agents = append(s.cfg.Agents, config.Agent{Name: "agent_b", OwnerID: config.NewAgentOwnerID(), Toolset: config.FullToolset()})
	s.mu.Unlock()
	post := func(body any) *httptest.ResponseRecorder {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		s.agentsEndpoint(w, httptest.NewRequest(http.MethodPost, "/api/agents", bytes.NewReader(raw)))
		if w.Code != 200 {
			t.Fatalf("request failed: %d %s", w.Code, w.Body.String())
		}
		return w
	}
	inventory := func(id string) agentRemoval {
		t.Helper()
		var data agentRemoval
		if err := json.Unmarshal(post(map[string]any{"action": "delete-preview", "id": id}).Body.Bytes(), &data); err != nil {
			t.Fatal(err)
		}
		return data
	}
	original := f.session.OwnerIDCopy()
	post(map[string]any{"action": "update", "id": "coder", "name": "Builder"})
	if got := inventory("builder"); got.Own != 1 || got.Shared != 0 {
		t.Fatalf("renamed inventory: %+v", got)
	}
	post(map[string]any{"action": "delete", "id": "builder"})
	post(map[string]any{"action": "add", "name": "Coder"})
	replacement, ok := s.ConfigSnapshot().Agent("coder")
	if !ok || original == "" || original == replacement.OwnerID {
		t.Fatal("recreated identity")
	}
	postAgentConnection(t, s, "coder", `{"action":"set","connection_id":"old"}`)
	fresh, err := f.registry.Create("Fresh", "coder", f.server.roots.Data)
	if err != nil {
		t.Fatal(err)
	}
	ambiguous, err := f.registry.Create("Ambiguous", "coder", f.server.roots.Data)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.writers.Write(events.New(events.SessionUpdated, ambiguous.ID, "", map[string]string{"agent_id": "builder"})); err != nil {
		t.Fatal(err)
	}
	data := inventory("coder")
	if len(data.Chats) != 1 || data.Chats[0].ID != fresh.ID {
		t.Fatalf("replacement inventory: %+v", data)
	}
	post(map[string]any{"action": "delete", "id": "coder", "remove_data": true, "shared_chats": true, "preview": data.Token})
	for _, id := range []string{f.session.ID, ambiguous.ID} {
		if _, err := os.Stat(filepath.Join(f.writers.ChatDir(), id+".jsonl")); err != nil {
			t.Fatal(err)
		}
	}
}
