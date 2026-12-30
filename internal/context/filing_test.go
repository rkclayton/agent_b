package contextmgr

import (
	"strings"
	"testing"

	"harness/internal/events"
	"harness/internal/session"
)

func TestFilingScope769(t *testing.T) {
	m := events.Message{Role: "tool", ID: "m-8", Name: "shell", ToolCallID: "c", Tokens: 10001, Content: strings.Repeat("sample", 1800), Category: "results"}
	for _, change := range []func(*events.Message){
		func(m *events.Message) { m.Name = "read_file" }, func(m *events.Message) { m.Name = "ask" }, func(m *events.Message) { m.Name = "delegate" },
		func(m *events.Message) { m.Role = "user" }, func(m *events.Message) { m.Category = "files" }, func(m *events.Message) { m.Tokens = 3000 },
		func(m *events.Message) { m.Elided = true }, func(m *events.Message) { m.ProtectedResult = true }, func(m *events.Message) { m.Attachments = []events.Attachment{{Path: "image.png"}} },
	} {
		other := m
		change(&other)
		if len(FilingBatch([]events.Message{m, other}, 100000)) != 1 {
			t.Fatal("exemption lost", other.Name)
		}
	}
	below := m
	below.Tokens = 5000
	if len(FilingBatch([]events.Message{below, below}, 100000)) != 0 {
		t.Fatal("filed at exactly 10%")
	}
	s := &session.Session{ID: "unmanaged"}
	s.Append(m)
	batch := FilingBatch(s.RunMessages(), 100000)
	if len(batch) != 1 {
		t.Fatal("no batch above 10%")
	}
	FileResults(s, events.NewBus(), "run", batch)
	if got := s.RunMessages()[0]; got.Elided || got.Content != m.Content {
		t.Fatal("lost unsaved result")
	}
}
