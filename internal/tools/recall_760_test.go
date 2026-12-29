package tools

import (
	"encoding/json"
	"errors"
	"harness/internal/events"
	"strings"
	"testing"
)

func TestRecordWords760(t *testing.T) {
	_, r, s := recallWithRecord(t, "one child", "older build release stage")
	const line = "agent_b-android release needs AGENTB_EMULATOR_HOST in the child env"
	if _, err := r.memory.SaveRecord(s.OwnerID, "build instructions", "unrelated\n"+line+"\nlast", "", true); err != nil {
		t.Fatal(err)
	}
	d := r.CallDetailed(t.Context(), s, map[string]any{"query": "AGENTB_EMULATOR_HOST release child env", "limit": 1.0})
	var result struct{ Entries []recallEntry }
	if d.Err != nil || json.Unmarshal([]byte(d.Content), &result) != nil || len(result.Entries) != 1 || result.Entries[0].Source != "record" || !d.Untrusted || !strings.Contains(d.Content, line) {
		t.Fatal(d.Err, d.Content)
	}
}
func TestRecallRanksAndPages760(t *testing.T) {
	_, r, s := recallWithRecord(t, "in path/old-build.env", "Build token with child", "build child", "build X child")
	for i, id := range []string{"m3", "m4", "m2", "m1"} {
		got := callRecall(t, r, s, map[string]any{"query": "BUILD child", "offset": float64(i), "limit": 1.0})
		if got.Total != 4 || len(got.Entries) != 1 || got.Entries[0].Message.ID != id {
			t.Fatal(i, got)
		}
	}
	out, err := r.Call(t.Context(), s, map[string]any{"query": "old_build nope"})
	if err != nil || !strings.Contains(out, `"found":["old_build"]`) || !strings.Contains(out, `"missing":["nope"]`) {
		t.Fatal(err, out)
	}
}

type unavailableChat760 struct{}

func (unavailableChat760) ReadChatHistory(string, string, int, int) (events.ChatHistoryResult, error) {
	return events.ChatHistoryResult{}, errors.New("private failure")
}
func TestUnavailableChatStillSearchesRecords760(t *testing.T) {
	_, r, s, _ := memoryTools(t)
	if _, err := r.memory.SaveRecord(s.OwnerID, "visible", "visible body", "", false); err != nil {
		t.Fatal(err)
	}
	r.record = func() ChatHistoryReader { return unavailableChat760{} }
	out, err := r.Call(t.Context(), s, map[string]any{"query": "visible"})
	if err != nil || !strings.Contains(out, `"unavailable":["chat"]`) || !strings.Contains(out, `"source":"record"`) || strings.Contains(out, "private failure") {
		t.Fatal(err, out)
	}
}
