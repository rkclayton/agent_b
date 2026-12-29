package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"harness/internal/chatstore"
	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/session"
)

func TestPastChatRecall366(t *testing.T) {
	writers, err := events.NewWriters(filepath.Join(t.TempDir(), "logs"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { writers.Close() })
	store := chatstore.New(writers.ChatDir())
	cfg := config.Config{Agents: []config.Agent{{Name: "reader", OwnerID: config.NewAgentOwnerID()}, {Name: "private", OwnerID: config.NewAgentOwnerID(), Private: true}}}
	add := func(id, owner string) {
		t.Helper()
		if _, err := store.Create(id, id, time.Now()); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(writers.ChatDir(), id+".jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		emit := func(kind string, d any) {
			if err := json.NewEncoder(f).Encode(events.New(kind, id, "", d)); err != nil {
				t.Fatal(err)
			}
		}
		a, _ := cfg.Agent(owner)
		emit(events.SessionCreated, map[string]any{"session": map[string]string{"agent_id": owner, "owner_id": a.OwnerID}})
		emit(events.MessageAppended, events.MessageAppendData{Message: events.Message{Role: "tool", Category: "results", Content: "hidden tool detail"}})
		emit(events.MessageAppended, events.MessageAppendData{Message: events.Message{ID: "m-redacted", Role: "user", Category: "history", Content: "hidden earlier value"}})
		emit(events.MessageUpdated, map[string]any{"id": "m-redacted", "patch": map[string]any{"content": "[redacted]"}})
		emit(events.MessageAppended, events.MessageAppendData{Message: events.Message{ID: "m-1", Role: "user", Category: "history", Content: "before\nfixture phrase\nafter", Reasoning: "hidden reasoning"}})
	}
	for _, id := range []string{"first", "second", "archived"} {
		add(id, "reader")
	}
	add("private", "private")
	for _, id := range []string{"legacy-mixed", "legacy-unproven"} {
		add(id, "reader")
		f, err := os.OpenFile(filepath.Join(writers.ChatDir(), id+".jsonl"), os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			t.Fatal(err)
		}
		if err = json.NewEncoder(f).Encode(events.New(events.SessionUpdated, id, "", map[string]string{"agent_id": "private"})); err != nil {
			t.Fatal(err)
		}
		if id == "legacy-mixed" {
			if err = json.NewEncoder(f).Encode(events.New(events.SessionUpdated, id, "", map[string]string{"agent_id": "reader", "owner_id": cfg.Agents[0].OwnerID})); err != nil {
				t.Fatal(err)
			}
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.SetArchived("archived", true); err != nil {
		t.Fatal(err)
	}
	search := func(q string, archive bool, offset, limit int) pastSearchPage {
		t.Helper()
		result, err := pastChatSearch(context.Background(), writers, nil, cfg, cfg.Agents[0].OwnerID, "current", q, archive, offset, limit)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	page := search("Fixture Phrase", false, 0, 20)
	if ranked := search("after FIX-TURE", false, 0, 20); ranked.total != 2 || ranked.entries[0].Historical.Match.Score != 2 {
		t.Fatalf("word search %+v", ranked)
	}
	if page.total != 2 || page.archived != 1 || len(page.catalog) != 2 || len(page.entries) != 2 {
		t.Fatalf("default page: %+v", page)
	}
	for _, e := range page.entries {
		if e.Title == "" || e.Date == "" || !e.Untrusted || e.Historical.Line != 2 || e.Historical.Text != "before\nfixture phrase\nafter" {
			t.Fatalf("bad excerpt: %+v", e)
		}
	}
	recall := NewRecall(nil, func() ChatHistoryReader { return writers })
	recall.SetConfig(func() config.Config { return cfg })
	content, err := json.Marshal(map[string]any{"entries": page.entries})
	if err != nil {
		t.Fatal(err)
	}
	retained := events.Message{Name: "recall", Role: "tool", Content: string(content)}
	caller := &session.Session{AgentID: "reader", OwnerID: cfg.Agents[0].OwnerID}
	if got := recall.RetainedContent(context.Background(), caller, retained); got != retained.Content {
		t.Fatal("eligible quotation missing from replay")
	}
	cfg.Agents[0].Private = true
	if got := recall.RetainedContent(context.Background(), &session.Session{AgentID: "different"}, retained); strings.Contains(got, "fixture phrase") {
		t.Fatal("private quotation replayed after reassignment")
	}
	previousOwner := cfg.Agents[0].OwnerID
	cfg.Agents[0].OwnerID = config.NewAgentOwnerID()
	replacement := &session.Session{AgentID: "reader", OwnerID: cfg.Agents[0].OwnerID}
	if got := recall.RetainedContent(context.Background(), replacement, retained); strings.Contains(got, "fixture phrase") {
		t.Fatal("replacement replayed former owner's quotation")
	}
	if page := search("fixture", true, 0, 20); page.total != 0 || len(page.catalog) != 0 {
		t.Fatal("replacement indexed former owner's history", page)
	}
	cfg.Agents[0].OwnerID = previousOwner
	cfg.Agents[0].Private = false
	for _, q := range []string{"hidden", "absent"} {
		p := search(q, false, 0, 20)
		if p.total != 0 || p.archived != 1 {
			t.Fatalf("unexpected matches: %+v", p)
		}
	}
	p := search("phrase", true, 1, 1)
	if len(p.entries) != 1 || p.total != 3 {
		t.Fatalf("archive page: %+v", p)
	}
	if err := store.SetArchived("archived", false); err != nil {
		t.Fatal(err)
	}
	if p := search("phrase", false, 0, 20); len(p.catalog) != 3 || p.archived != 0 {
		t.Fatal(p)
	}
	e, ok, err := store.Find("second")
	if err != nil || !ok {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(e.Path, chatstore.MetadataFile)); err != nil {
		t.Fatal(err)
	}
	if got := recall.RetainedContent(context.Background(), caller, retained); strings.Contains(got, "fixture phrase") {
		t.Fatal("deleted quotation replayed")
	}
	p = search("phrase", true, 0, 20)
	encoded, _ := json.Marshal(p.entries)
	if p.total != 2 || strings.Contains(string(encoded), "second") || strings.Contains(string(encoded), "private") {
		t.Fatal(string(encoded))
	}
	for i := 0; i < 33; i++ {
		add(fmt.Sprintf("fixture-%02d", i), "reader")
	}
	full := search("phrase", false, 32, 3)
	if len(full.catalog) != 32 || full.more != 3 || full.total != 35 || len(full.entries) != 3 {
		t.Fatalf("catalog or page at bound: %d/%d/%d/%d", len(full.catalog), full.more, full.total, len(full.entries))
	}

}
