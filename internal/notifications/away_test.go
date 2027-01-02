package notifications

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"harness/internal/broker"
	"harness/internal/events"
)

// openPhone is a phone that says which chat it has open.
type openPhone struct {
	open     string
	lines    []string
	approval *broker.PushApproval
}

func (p *openPhone) NotificationState() string { return "ready" }
func (p *openPhone) OpenChat() string          { return p.open }
func (p *openPhone) Notify(_ context.Context, kind, chat, line string, approval *broker.PushApproval) (string, error) {
	p.approval = approval
	p.lines = append(p.lines, kind+"|"+chat+"|"+line)
	return "accepted", nil
}

type awayFixture struct {
	*Manager
	phone  *openPhone
	now    time.Time
	writes int
}

func newAwayFixture(line string, failure error) *awayFixture {
	f := &awayFixture{phone: &openPhone{}, now: time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)}
	f.Manager = presenceManager(&attendingStandIn{}, f.phone)
	f.away.now = func() time.Time { return f.now }
	f.SetLineWriter(func(context.Context, string, string) (string, error) { f.writes++; return line, failure })
	return f
}
func (f *awayFixture) pass(d time.Duration) {
	f.now = f.now.Add(d)
	f.look()
	f.releaseHeld(context.Background())
}
func (f *awayFixture) raise(kind, run string, data map[string]any) {
	f.deliverEvent(context.Background(), events.New(kind, "c", run, data))
}

var done = map[string]any{"reason": "done"}

// Acceptance 1, and the misfire this was found from: an alert seconds after the phone left the
// chat went out at once, because only this PC's window counted and only at that moment.
func TestAnAlertWaitsUntilTheChatHasBeenLeftFiveMinutes3cm(t *testing.T) {
	f := newAwayFixture("Finished the export", nil)
	f.phone.open = "c"
	f.pass(0)
	f.raise(events.RunStopped, "r1", done)
	f.phone.open = ""
	f.pass(0)
	f.pass(2 * awayWait)
	if len(f.phone.lines) != 0 || f.writes != 0 {
		t.Fatalf("a run that ended in sight alerted: %v writes=%d", f.phone.lines, f.writes)
	}

	f.phone.open = "c"
	f.pass(0)
	f.phone.open = ""
	f.pass(0)
	f.pass(time.Minute)
	f.raise(events.RunStopped, "r2", done)
	f.pass(4*time.Minute - time.Second)
	if len(f.phone.lines) != 0 || f.writes != 0 {
		t.Fatalf("it alerted before five minutes: %v writes=%d", f.phone.lines, f.writes)
	}
	f.pass(time.Second)
	if len(f.phone.lines) != 1 || f.phone.lines[0] != "run_stopped|c|Finished the export" {
		t.Fatalf("lines=%v", f.phone.lines)
	}

	f.phone.open = "c"
	f.pass(0)
	f.phone.open = ""
	f.pass(0)
	f.raise(events.RunStopped, "r3", done)
	f.PhoneOpened("c") // opened and left again between two looks
	f.pass(2 * awayWait)
	if len(f.phone.lines) != 1 || f.writes != 1 {
		t.Fatalf("it alerted after the person came back: %v writes=%d", f.phone.lines, f.writes)
	}
}

// A card raised in front of the person and left unanswered still reaches them; one answered does not.
func TestAnUnansweredCardAlertsAfterThePersonLeaves3cm(t *testing.T) {
	for _, answered := range []bool{false, true} {
		f := newAwayFixture("Needs approval", nil)
		f.phone.open = "c"
		f.pass(0)
		f.raise(events.ApprovalRequired, "r", map[string]any{"call_id": "k", "name": "shell"})
		f.pass(2 * awayWait)
		if len(f.phone.lines) != 0 {
			t.Fatalf("alerted in sight: %v", f.phone.lines)
		}
		f.phone.open = ""
		f.pass(0)
		if answered {
			f.answered("c", "k")
		}
		f.pass(awayWait)
		if want := map[bool]int{false: 1, true: 0}[answered]; len(f.phone.lines) != want {
			t.Fatalf("answered=%v lines=%v", answered, f.phone.lines)
		}
	}
}

// Acceptance 2: each of the four carries the model's line, and the card's when that fails or
// cannot be shown.
func TestEachKindCarriesALine3cm(t *testing.T) {
	kinds := []struct {
		name, event, card string
		data              map[string]any
	}{
		{"approval", events.ApprovalRequired, "Approval needed: run script", map[string]any{"call_id": "k", "name": "run_script"}},
		{"question", events.ApprovalRequired, "The agent asked a question", map[string]any{"call_id": "k", "name": "ask", "kind": "question", "question": "Which one?"}},
		{"finished", events.RunStopped, "Run finished", done},
		{"stopped", events.RunStopped, "Run stopped", map[string]any{"reason": "error"}},
	}
	writers := []struct {
		name, line string
		err        error
		own        bool
	}{
		{"written", "Needs a yes to go on", nil, true},
		{"failed", "", errors.New("slow"), false},
		{"empty", " \n", nil, false},
		{"long", strings.Repeat("a b ", 30), nil, false},
		{"path", `Changed C:\\work\\a.txt`, nil, false},
		{"address", "Wrote to alex@example.com", nil, false},
	}
	for _, kind := range kinds {
		for _, writer := range writers {
			t.Run(kind.name+"/"+writer.name, func(t *testing.T) {
				f := newAwayFixture(writer.line, writer.err)
				f.raise(kind.event, "r", kind.data)
				want := kind.card
				if writer.own {
					want = writer.line
				}
				if len(f.phone.lines) != 1 || !strings.HasSuffix(f.phone.lines[0], "|c|"+want) {
					t.Fatalf("lines=%v want %q", f.phone.lines, want)
				}
			})
		}
	}
}

// What is held stays bounded, and a look costs the same with it full.
func TestHeldAlertsAreBounded3cm(t *testing.T) {
	f := newAwayFixture("x", nil)
	f.away.started = f.now
	for index := range alertMemory * 3 {
		f.deliverEvent(context.Background(), events.New(events.RunStopped, fmt.Sprint("c", index), "r", done))
	}
	started := time.Now()
	f.pass(0)
	t.Logf("one look and release with %d held: %s", len(f.away.held), time.Since(started))
	if len(f.away.held) != alertMemory || len(f.phone.lines) != 0 {
		t.Fatalf("held=%d sent=%d", len(f.away.held), len(f.phone.lines))
	}
}

// An approval's push carries its card, confirm mark included; a question's does not.
func TestAnApprovalAlertCarriesItsCard(t *testing.T) {
	choices := [][]string{{"once", "Allow once"}, {"deny", "Deny"}}
	for _, test := range []struct {
		data map[string]any
		want *broker.PushApproval
	}{
		{map[string]any{"call_id": "call-1", "name": "shell", "approval_choices": choices, "confirm": true}, &broker.PushApproval{CallID: "call-1", Choices: choices, Confirm: true}},
		{map[string]any{"call_id": "call-1", "name": "shell", "approval_choices": choices}, &broker.PushApproval{CallID: "call-1", Choices: choices}},
		{map[string]any{"call_id": "call-1", "name": "ask", "kind": "question"}, nil},
	} {
		f := newAwayFixture("A line", nil)
		f.pass(0)
		f.pass(6 * time.Minute)
		f.raise(events.ApprovalRequired, "r1", test.data)
		f.pass(6 * time.Minute)
		if len(f.phone.lines) != 1 || !reflect.DeepEqual(f.phone.approval, test.want) {
			t.Fatalf("%v: lines %v, card %+v", test.data, f.phone.lines, f.phone.approval)
		}
	}
}

func TestAgentJobAlertIdentity(t *testing.T) {
	f := newAwayFixture("A line", nil)
	f.pass(0)
	f.pass(6 * time.Minute)
	f.raise(events.ApprovalRequired, "r1", map[string]any{"name": "shell", "agent_name": "Beta", "agent_job": &events.AgentJob{FromTitle: "Reports"}})
	f.pass(6 * time.Minute)
	if len(f.phone.lines) != 1 || !strings.Contains(f.phone.lines[0], "Beta · job for Reports") {
		t.Fatal(f.phone.lines)
	}
}
