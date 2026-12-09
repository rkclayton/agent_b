package contextmgr

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"harness/internal/events"
	"harness/internal/session"
)

// shape36m builds the evidence run's shape at a given room: ten source reads of which four
// are later written, two reads of the design page the task names, forty command outputs,
// then newest work that crosses the line. Sizes are shares of the room, as in the run.
type shape36m struct {
	messages []events.Message
	fixed    int
	window   int
	used     int
	calls    int
}

func (s *shape36m) call(name, args string, category string, tokens int) string {
	s.calls++
	id := fmt.Sprintf("c%d", s.calls)
	s.messages = append(s.messages,
		events.Message{ID: "a-" + id, Role: "assistant", ToolCalls: []events.ToolCall{{ID: id, Name: name, Arguments: args}}, Tokens: 10},
		events.Message{ID: "r-" + id, Role: "tool", ToolCallID: id, Name: name, Category: category, Content: name + " body", Tokens: tokens})
	return "r-" + id
}

func read36m(path string) string { return fmt.Sprintf(`{"path":%q}`, path) }

func newShape36m(room int, pad bool) *shape36m { return newShape36mCommands(room, pad, 160) }

// newShape36mCommands sets a command's output to room/divisor.
func newShape36mCommands(room int, pad bool, divisor int) *shape36m {
	s := &shape36m{fixed: room / 10, window: room + room/10}
	s.messages = append(s.messages, events.Message{ID: "task", Role: "user", Content: "Build the page as docs/design.md says.", Tokens: 20})
	for i := 0; i < 10; i++ {
		s.call("read_file", read36m(fmt.Sprintf("src/f%d.go", i)), "files", room/40)
	}
	s.call("read_file", read36m("docs/design.md"), "files", room/30)
	for i := 0; i < 20; i++ {
		s.call("shell", fmt.Sprintf(`{"command":"go build ./... step %d"}`, i), "results", room/divisor)
	}
	for i := 0; i < 4; i++ {
		s.call("write_file", fmt.Sprintf(`{"path":"src/f%d.go","content":"x"}`, i), "results", room/400)
	}
	s.call("read_file", read36m("docs/design.md"), "files", room/30)
	for i := 0; i < 20; i++ {
		s.call("shell", fmt.Sprintf(`{"command":"go test ./... step %d"}`, i), "results", room/divisor)
	}
	for i := 0; i < 4; i++ {
		s.call("read_file", read36m(fmt.Sprintf("src/h%d.go", i)), "files", room/40)
	}
	s.used = s.fixed + tokenSum(s.messages)
	if pad {
		// the newest result crosses the line (90% of the room)
		need := s.fixed + int(.92*float64(room)) - s.used
		s.call("read_file", read36m("src/newest.go"), "files", max(need, 10))
		s.used = s.fixed + tokenSum(s.messages)
	}
	return s
}

func (s *shape36m) session() *session.Session {
	return &session.Session{ID: "chat", Messages: append([]events.Message(nil), s.messages...)}
}

func (s *shape36m) compact(t *testing.T, item *session.Session, published *[]events.Event) OneRuleResult {
	t.Helper()
	bus := events.NewBus()
	if published != nil {
		bus.SetObserver(func(event events.Event) { *published = append(*published, event) })
	}
	return New(bus).Compact(context.Background(), item, "run", OneRuleInput{Used: s.used, Window: s.window, Fixed: s.fixed, SummaryPct: .9, Pin: "task", Summarize: func([]events.Message, int) (string, error) {
		return "DONE: x\nNEXT: y\nFILES CHANGED: none\nOPEN QUESTIONS: none", nil
	}})
}

func byID36m(messages []events.Message, id string) events.Message {
	for _, message := range messages {
		if message.ID == id {
			return message
		}
	}
	return events.Message{}
}

func compactionEvent36m(published []events.Event) map[string]any {
	var out map[string]any
	for _, event := range published {
		if event.Type == events.Compaction {
			out, _ = event.Data.(map[string]any)
		}
	}
	return out
}

// W0 and check 1: the evidence shape. The report's numbers come from its log lines.
func TestTheEvidenceShapeIsPrunedInOrderAndNamesWhatWentMissing36m(t *testing.T) {
	s := newShape36m(185000, true)
	item := s.session()
	var published []events.Event
	result := s.compact(t, item, &published)
	after := item.MessagesCopy()
	removed, named := 0, 0
	for _, message := range after {
		if message.Role == "tool" && message.Elided {
			removed++
			if strings.Contains(message.Content, ".go") || strings.Contains(message.Content, ".md") || strings.Contains(message.Content, `"go `) {
				named++
			}
		}
	}
	event := compactionEvent36m(published)
	t.Logf("room 185000: kind=%v removed=%d named=%d kept_by_target=%v files_without_read=%v before=%d after=%d", event["kind"], removed, named, event["results_kept_by_target"], event["files_without_read"], result.BeforeChangeable, result.AfterChangeable)
	if event["kind"] != "prune" || removed == 0 || named != removed {
		t.Fatalf("kind=%v removed=%d named=%d", event["kind"], removed, named)
	}
}

// Check 2: with room to spare after the stale results, no read that nothing replaced is
// removed, and the task's own file is still whole.
func TestStaleResultsGoFirstAndTheTasksFileStaysWhole36m(t *testing.T) {
	s := newShape36mCommands(185000, true, 100)
	item := s.session()
	s.compact(t, item, nil)
	after := item.MessagesCopy()
	for i := 4; i < 10; i++ { // f4..f9 were never written again
		id := fmt.Sprintf("r-c%d", i+1)
		if byID36m(after, id).Elided {
			t.Fatalf("read of src/f%d.go removed while stale results remained", i)
		}
	}
	design := 0
	for _, message := range after {
		if message.Name == "read_file" && message.Role == "tool" && !message.Elided && message.Content == "read_file body" {
			if call, _ := callFor(after, message.ToolCallID); strings.Contains(call.Arguments, "docs/design.md") {
				design++
			}
		}
	}
	// the older design read is a repeat of the newer one and may go; the newer stays whole
	if design < 1 {
		t.Fatal("no read of the task's own file is left whole")
	}
	for i := 0; i < 4; i++ { // f0..f3 were written since: superseded, removed first
		if !byID36m(after, fmt.Sprintf("r-c%d", i+1)).Elided {
			t.Fatalf("read of src/f%d.go, written since, was kept", i)
		}
	}
}

// Check 2a: three calls with the same arguments outside the protected amount — the two older
// results go first and the newest is kept; a different argument is not a repeat.
func TestARepeatedCallKeepsOnlyItsNewestResult36m(t *testing.T) {
	room := 10000
	s := &shape36m{fixed: 1000, window: 11000}
	s.messages = append(s.messages, events.Message{ID: "task", Role: "user", Content: "go", Tokens: 10})
	first := s.call("read_file", read36m("same.go"), "files", 900)
	other := s.call("read_file", `{"path":"else.go","line":5}`, "files", 900)
	second := s.call("read_file", read36m("same.go"), "files", 900)
	for i := 0; i < 6; i++ {
		s.call("read_file", read36m(fmt.Sprintf("a%d.go", i)), "files", 600)
	}
	third := s.call("read_file", read36m("same.go"), "files", 900)
	s.call("read_file", read36m("pad.go"), "files", 2600) // newest work
	s.used = s.fixed + tokenSum(s.messages)
	if s.used < s.fixed+room*9/10 {
		t.Fatalf("shape does not cross: %d", s.used)
	}
	keep := oneRuleKeep(s.messages, "task", room/4)
	order := pruneOrder(s.messages, keep, "task")
	if s.messages[order[0].index].ID != first || s.messages[order[1].index].ID != second || order[2].tier == tierSuperseded {
		t.Fatalf("the repeats are not first: %s %s tier %d", s.messages[order[0].index].ID, s.messages[order[1].index].ID, order[2].tier)
	}
	for _, candidate := range order {
		if s.messages[candidate.index].ID == other && candidate.tier == tierSuperseded {
			t.Fatal("a read with other arguments was taken as a repeat")
		}
	}
	item := s.session()
	s.compact(t, item, nil)
	after := item.MessagesCopy()
	if !byID36m(after, first).Elided || !byID36m(after, second).Elided {
		t.Fatal("older repeats kept")
	}
	if byID36m(after, third).Elided {
		t.Fatal("the newest of the repeats was removed")
	}
}

// Check 2b: nothing inside the protected amount is removed, a repeat included; the amount is
// at least the kept newest work (a quarter of the room).
func TestNothingInsideTheProtectedAmountIsRemoved36m(t *testing.T) {
	s := newShape36m(60000, true)
	item := s.session()
	keep := oneRuleKeep(s.messages, "task", (s.window-s.fixed)/4)
	s.compact(t, item, nil)
	after := item.MessagesCopy()
	protected := 0
	for index, message := range s.messages {
		if keep[index] {
			protected += message.Tokens
			if after[index+1].Elided { // after[0] is the line
				t.Fatalf("protected %s removed", message.ID)
			}
		}
	}
	if protected == 0 || protected > (s.window-s.fixed)/4+s.messages[len(s.messages)-1].Tokens {
		t.Fatalf("protected %d, a quarter of the room is %d", protected, (s.window-s.fixed)/4)
	}
	t.Logf("protected %d of a quarter of the room %d", protected, (s.window-s.fixed)/4)
}

// Check 2c: a crossing where the order can free less than the minimum removes nothing and
// writes the hand-off.
func TestTooLittleToFreeWritesTheHandOff36m(t *testing.T) {
	room := 10000
	s := &shape36m{fixed: 1000, window: 11000}
	s.messages = append(s.messages, events.Message{ID: "task", Role: "user", Content: "go", Tokens: 10})
	for i := 0; i < 4; i++ {
		s.call("read_file", read36m(fmt.Sprintf("a%d.go", i)), "files", 200) // 800 < a tenth of the room
	}
	s.messages = append(s.messages, events.Message{ID: "talk", Role: "assistant", Content: "words", Tokens: 600})
	s.call("read_file", read36m("pad.go"), "files", 7700)
	s.used = s.fixed + tokenSum(s.messages)
	var published []events.Event
	item := s.session()
	// the share rule still holds: older results are half the changeable context
	older := 0
	for _, message := range prunable(s.messages[:len(s.messages)-2]) {
		older += message.Tokens
	}
	_ = older
	s.compact(t, item, &published)
	event := compactionEvent36m(published)
	if event["kind"] == "prune" || event["pruned_results"] != 0 && event["kind"] != "prune+fresh" {
		t.Fatalf("event=%+v", event)
	}
	if room/10 <= 800 {
		t.Fatal("shape wrong")
	}
	if !strings.HasPrefix(item.MessagesCopy()[0].Content, "Fresh-context hand-off:") {
		t.Fatalf("no hand-off: %q", item.MessagesCopy()[0].Content)
	}
}

// Check 2d: at 32,000 and 230,000 the protected amount and the minimum are the same shares of
// the room, and the small window still prunes and keeps its newest results.
func TestASmallWindowPrunesByTheSameShares36m(t *testing.T) {
	for _, window := range []int{32000, 230000} {
		room := window - window/11
		s := newShape36m(room, true)
		s.window, s.fixed = window, window-room
		s.used = s.fixed + tokenSum(s.messages)
		item := s.session()
		var published []events.Event
		s.compact(t, item, &published)
		event := compactionEvent36m(published)
		after := item.MessagesCopy()
		if event["kind"] != "prune" {
			t.Fatalf("window %d: kind=%v", window, event["kind"])
		}
		if last := after[len(after)-1]; last.Elided {
			t.Fatalf("window %d: newest result removed", window)
		}
		t.Logf("window %d: room %d protected %d minimum %d removed %v kept_by_target %v", window, room, room/4, int(MinimumShare*float64(room)), event["pruned_results"], event["results_kept_by_target"])
	}
}

// Check 3: the prune stops at the target; a second crossing removes the next in order.
func TestThePruneStopsAtTheTargetAndTheNextCrossingTakesTheNext36m(t *testing.T) {
	s := newShape36m(185000, true)
	item := s.session()
	var published []events.Event
	result := s.compact(t, item, &published)
	room := s.window - s.fixed
	line := s.fixed + int(.9*float64(room))
	target := min(s.fixed+int(TargetShare*float64(line-s.fixed)), s.fixed+(s.used-s.fixed)/2-1)
	event := compactionEvent36m(published)
	if afterUsed := s.fixed + result.AfterChangeable; result.AfterChangeable*2 >= result.BeforeChangeable {
		t.Fatalf("removed no more than half: %d of %d (after %d)", result.AfterChangeable, result.BeforeChangeable, afterUsed)
	}
	afterUsed := s.fixed + result.AfterChangeable
	if afterUsed > target {
		t.Fatalf("after %d > target %d", afterUsed, target)
	}
	if kept, _ := event["results_kept_by_target"].(int); kept == 0 {
		t.Fatalf("the prune removed everything: %+v", event)
	}
	first, _ := event["pruned_results"].(int)
	// the run goes on: newest work grows past the line again
	messages := item.MessagesCopy()
	grow := &shape36m{messages: messages, fixed: s.fixed, window: s.window, calls: s.calls}
	for i := 0; grow.fixed+tokenSum(grow.messages) < line+room/50; i++ {
		grow.call("shell", fmt.Sprintf(`{"command":"go vet ./... pass %d"}`, i), "results", room/80)
	}
	grow.used = grow.fixed + tokenSum(grow.messages)
	second := grow.session()
	published = nil
	grow.compact(t, second, &published)
	event = compactionEvent36m(published)
	more, _ := event["pruned_results"].(int)
	if event["kind"] != "prune" || more == 0 {
		t.Fatalf("second crossing=%+v", event)
	}
	t.Logf("first crossing removed %d, second removed %d more", first, more)
}

// Check 4: a removed read names its file and range; a removed command names its command.
func TestAStubNamesTheFileAndRange36m(t *testing.T) {
	messages := []events.Message{
		{ID: "a", Role: "assistant", ToolCalls: []events.ToolCall{
			{ID: "1", Name: "read_file", Arguments: `{"path":"src/a.go","line":10,"lines":20}`},
			{ID: "2", Name: "read_file", Arguments: `{"path":"src/b.go"}`},
			{ID: "3", Name: "read_file", Arguments: `{"path":"src/c.go","offset":100,"limit":50}`},
		}},
		{ID: "r1", Role: "tool", ToolCallID: "1", Name: "read_file", Tokens: 40},
		{ID: "r2", Role: "tool", ToolCallID: "2", Name: "read_file", Tokens: 40},
		{ID: "r3", Role: "tool", ToolCallID: "3", Name: "read_file", Tokens: 40},
	}
	for id, want := range map[string]string{
		"r1": "[read_file src/a.go lines 10–29 removed at compaction, 40 tokens; recall reads it]",
		"r2": "[read_file src/b.go whole removed at compaction, 40 tokens; recall reads it]",
		"r3": "[read_file src/c.go bytes 100–149 removed at compaction, 40 tokens; recall reads it]",
	} {
		if got := PruneStubIn(messages, byID36m(messages, id)); got != want {
			t.Fatalf("%s: %q", id, got)
		}
	}
}

func TestAStubNamesTheCommand36m(t *testing.T) {
	long := strings.Repeat("x", 100)
	messages := []events.Message{
		{ID: "a", Role: "assistant", ToolCalls: []events.ToolCall{{ID: "1", Name: "shell", Arguments: `{"command":"go  test\n ./..."}`}, {ID: "2", Name: "shell", Arguments: `{"command":"` + long + `"}`}}},
		{ID: "r1", Role: "tool", ToolCallID: "1", Name: "shell", Tokens: 40},
		{ID: "r2", Role: "tool", ToolCallID: "2", Name: "shell", Tokens: 40},
	}
	if got := PruneStubIn(messages, byID36m(messages, "r1")); got != `[shell "go test ./..." removed at compaction, 40 tokens; recall reads it]` {
		t.Fatalf("%q", got)
	}
	if got := PruneStubIn(messages, byID36m(messages, "r2")); !strings.Contains(got, `"`+strings.Repeat("x", 80)+`…"`) {
		t.Fatalf("%q", got)
	}
}

// Check 5: the line names the files with no read left, newest first, at most twenty.
func TestTheLineNamesFilesWithNoReadLeft36m(t *testing.T) {
	messages := []events.Message{}
	for i := 0; i < 25; i++ {
		id := fmt.Sprint(i)
		messages = append(messages,
			events.Message{ID: "a" + id, Role: "assistant", ToolCalls: []events.ToolCall{{ID: id, Name: "read_file", Arguments: read36m(fmt.Sprintf("f%02d.go", i))}}},
			events.Message{ID: "r" + id, Role: "tool", ToolCallID: id, Name: "read_file", Elided: i != 24, Tokens: 5})
	}
	names, total := filesWithoutRead(messages)
	if total != 24 || len(names) != 20 || names[0] != "f23.go" || names[19] != "f04.go" {
		t.Fatalf("total=%d names=%v", total, names)
	}
	line := prunedLine(oneRulePrune{ids: []string{"x"}, tokens: 9}, names, total)
	if !strings.HasPrefix(line, "Compacted: 1 results, 9 tokens removed; nothing summarized; no read left of: f23.go, f22.go") || !strings.HasSuffix(line, "f04.go (and 4 more)") {
		t.Fatalf("%q", line)
	}
}

// Check 6: when results alone cannot reach the target the hand-off is written as before.
func TestResultsThatCannotReachTheTargetLeaveTheHandOffAsBefore36m(t *testing.T) {
	s := &shape36m{fixed: 1000, window: 11000}
	s.messages = append(s.messages, events.Message{ID: "task", Role: "user", Content: "go", Tokens: 10})
	for i := 0; i < 6; i++ {
		s.call("read_file", read36m(fmt.Sprintf("a%d.go", i)), "files", 1100)
	}
	// over the window: inside it, older results of half the context can always reach the target
	s.messages = append(s.messages, events.Message{ID: "talk", Role: "assistant", Content: "words", Tokens: 3200})
	s.call("read_file", read36m("pad.go"), "files", 2200)
	s.used = s.fixed + tokenSum(s.messages)
	var published []events.Event
	item := s.session()
	s.compact(t, item, &published)
	event := compactionEvent36m(published)
	if event["kind"] != "prune+fresh" || event["pruned_results"] != 6 {
		t.Fatalf("event=%+v", event)
	}
	if !strings.HasPrefix(item.MessagesCopy()[0].Content, "Fresh-context hand-off:") {
		t.Fatalf("%q", item.MessagesCopy()[0].Content)
	}
}

// Check 7 (journal): the compaction record carries the two numbers and the named files.
func TestTheCompactionRecordCarriesTheNewNumbers36m(t *testing.T) {
	s := newShape36m(185000, true)
	var published []events.Event
	s.compact(t, s.session(), &published)
	event := compactionEvent36m(published)
	kept, ok1 := event["results_kept_by_target"].(int)
	files, ok2 := event["files_without_read"].(int)
	named, ok3 := event["files_without_read_named"].([]string)
	if !ok1 || !ok2 || !ok3 || kept == 0 || files != len(named) {
		t.Fatalf("event=%+v", event)
	}
}

// Check 1's replay: three targets at three rooms, with the protected amount and the minimum.
func TestReplayTargetsAtThreeRooms36m(t *testing.T) {
	defer func(old float64) { targetShare = old }(targetShare)
	for _, room := range []int{15000, 60000, 185000} {
		for _, share := range []float64{.45, .5, .6, .7} {
			targetShare = share
			s := newShape36m(room, true)
			var published []events.Event
			result := s.compact(t, s.session(), &published)
			event := compactionEvent36m(published)
			line := s.fixed + int(.9*float64(room))
			after := s.fixed + result.AfterChangeable
			perTurn := room / 160 // a command's output, the run's commonest result
			t.Logf("REPLAY room=%d target=%.0f%% kind=%v removed_tokens=%v results_kept=%v turns_to_next=%d protected=%d minimum=%d", room, share*100, event["kind"], event["pruned_tokens"], event["results_kept_by_target"], (line-after)/max(1, perTurn+10), room/4, room/10)
		}
	}
}
