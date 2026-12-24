package projection

import "testing"

func TestTheQuestionIsThePersonsMessageAboveTheAnswer(t *testing.T) {
	store := &Store{states: map[string]Snapshot{"s": {Chat: []ChatEntry{
		{Type: "user", Key: "u1", Text: "first"}, {Type: "agent", Key: "a1"},
		{Type: "user", Key: "u2", Text: "second"}, {Type: "tool", Key: "t"}, {Type: "agent", Key: "a2"},
	}}}}
	if got := store.FeedbackQuestion("s", "a2", 4); got != "second" {
		t.Fatal(got)
	}
	if got := store.FeedbackQuestion("s", "a2", 1); got != "" {
		t.Fatal("a stale position answered", got)
	}
}
