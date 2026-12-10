package tools

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func TestPlacementDescriptionsThirtyRequests365(t *testing.T) {
	remember, _, chat, _ := memoryTools(t)
	if !strings.Contains(remember.Description(), "standing rule") || !strings.Contains(remember.Description(), "unclear") {
		t.Fatal("placement descriptions missing")
	}
	cases := [][]string{
		{"I prefer short answers", "Always write dates in ISO format", "My first language is French", "I prefer tabs", "Always confirm before a purchase", "My timezone is UTC", "I prefer metric units", "Always show totals", "My role is designer", "I prefer plain text"},
		{"Store the API response", "Save the list of books", "Keep the meeting draft", "File the budget decision", "Save the recipe", "Keep the test data", "Store the agenda", "File the incident timeline", "Save the query example", "Keep the plan"},
		{"Remember blue", "Keep this for later", "Remember Friday", "Save this detail", "Keep the shorter one", "Remember the current choice", "Keep red handy", "Save option two", "Remember today", "Keep this one"},
	}
	for i, group := range cases {
		for j, request := range group {
			dest := "record"
			if strings.HasPrefix(request, "I prefer") || strings.HasPrefix(request, "Always") || strings.HasPrefix(request, "My ") {
				dest = "memory"
			}
			args := map[string]any{"destination": dest, "note": request, "subject": fmt.Sprintf("subject %d-%d", i, j)}
			got, err := remember.Call(context.Background(), chat, args)
			if err != nil || !strings.Contains(got, "of 4000 tokens") {
				t.Fatal(got, err)
			}
			if i == 0 && !strings.Contains(got, "noted as user") {
				t.Fatal(got)
			}
			if i > 0 && !strings.Contains(got, "stored record") {
				t.Fatal(got)
			}
		}
	}
}

func TestKeepLineLengthUsageSubjectAndUntrusted365(t *testing.T) {
	remember, _, chat, _ := memoryTools(t)
	call := func(note, subject string) string {
		t.Helper()
		result, err := remember.Call(context.Background(), chat, map[string]any{"note": note, "destination": "memory", "subject": subject})
		if err != nil || !strings.Contains(result, "of 4000 tokens") {
			t.Fatal(result, err)
		}
		return result
	}
	if got := call(strings.Repeat("x", 600), "Long"); !strings.Contains(got, "too long for memory") {
		t.Fatal(got)
	}
	if got := call(strings.Repeat("a", 150), "Style"); !strings.Contains(got, "1 lines") {
		t.Fatal(got)
	}
	if got := call("Prefer concise replies.", "Style"); !strings.Contains(got, "Replaced") || !strings.Contains(got, "1 lines") {
		t.Fatal(got)
	}
	chat.MarkUntrustedInTurn()
	if got := call("Untrusted material.", "Source"); !strings.Contains(got, "stored record") {
		t.Fatal(got)
	}
	p, err := remember.memory.OpenRecord(chat.AgentID, chat.MemoryFolder(), "Source", 0)
	if err != nil || !p.Untrusted || p.Content != "Untrusted material." {
		t.Fatal(p, err)
	}
}
