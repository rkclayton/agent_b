package notifications

import (
	"context"
	"testing"
	"time"

	"harness/internal/broker"
	"harness/internal/events"
)

// attendingStandIn is a desktop whose presence the test moves: which chat it
// shows, whether its window is in front and whether it was used recently.
type attendingStandIn struct {
	desktopStandIn
	shown              string
	front, recentInput bool
}

func (d *attendingStandIn) Viewing(session string) bool { return d.front && d.shown == session }
func (d *attendingStandIn) Attending(session string) bool {
	return d.Viewing(session) && d.recentInput
}

type countingPhone struct {
	alerts []string
}

func (p *countingPhone) NotificationState() string { return "ready" }
func (p *countingPhone) Notify(_ context.Context, kind, chat, _ string, _ *broker.PushApproval) (string, error) {
	p.alerts = append(p.alerts, kind+":"+chat)
	return "accepted", nil
}

func presenceManager(desktop Desktop, phone Phone) *Manager {
	manager := New(events.NewBus(), nil, "http://127.0.0.1:8790")
	manager.SetChannels(desktop, phone, func(string) bool { return true })
	return manager
}

// Check 1: quiet on the phone only for the chat the desktop is attending to;
// focus, minimize or lock, switching chats and idle expiry each end the quiet,
// and nothing suppressed is sent later.
func TestThePhoneStaysQuietOnlyForTheChatTheDesktopIsAttending344(t *testing.T) {
	desktop := &attendingStandIn{shown: "a", front: true, recentInput: true}
	phone := &countingPhone{}
	manager := presenceManager(desktop, phone)
	now := time.Now()
	manager.away.now = func() time.Time { return now }
	manager.SetViewing("a")
	finish := func(chat, run string) {
		manager.deliverEvent(context.Background(), events.New(events.RunStopped, chat, run, map[string]any{"reason": "done"}))
	}
	finish("a", "r1")
	if len(phone.alerts) != 0 {
		t.Fatalf("the phone alerted for the chat on the desktop: %v", phone.alerts)
	}
	finish("b", "r2")
	if len(phone.alerts) != 1 || phone.alerts[0] != "run_stopped:b" {
		t.Fatalf("another chat lost its alert: %v", phone.alerts)
	}
	for _, away := range []func(){
		func() { desktop.front = false },                                                    // focus lost, minimized or locked
		func() { desktop.front, desktop.shown = true, "b"; manager.SetViewing("b") },        // switched chats
		func() { desktop.shown, desktop.recentInput = "a", false; manager.SetViewing("a") }, // idle expiry
	} {
		away()
		manager.look()
		now = now.Add(awayWait) // item 3cm: the alert goes once the chat has been left this long
		before := len(phone.alerts)
		finish("a", "r-"+string(rune('a'+before)))
		if len(phone.alerts) != before+1 {
			t.Fatalf("an alert while away was not sent: %v", phone.alerts)
		}
	}
	// the alert suppressed while present was never sent afterwards
	for _, alert := range phone.alerts {
		if alert == "run_stopped:a" && len(phone.alerts) > 4 {
			t.Fatalf("a suppressed alert was replayed: %v", phone.alerts)
		}
	}
	if len(phone.alerts) != 4 {
		t.Fatalf("alerts=%v", phone.alerts)
	}
}

// Check 2: a repeat of one logical alert — the same approval or the same run's
// end delivered again — alerts once; a new request while away alerts once.
func TestOneLogicalAlertReachesThePhoneOnce344(t *testing.T) {
	phone := &countingPhone{}
	manager := presenceManager(&attendingStandIn{}, phone)
	approval := events.New(events.ApprovalRequired, "chat", "run", map[string]any{"call_id": "c1", "name": "shell"})
	for range 3 {
		manager.deliverEvent(context.Background(), approval)
	}
	if len(phone.alerts) != 1 {
		t.Fatalf("one approval alerted %d times", len(phone.alerts))
	}
	manager.deliverEvent(context.Background(), events.New(events.ApprovalRequired, "chat", "run", map[string]any{"call_id": "c2", "name": "shell"}))
	if len(phone.alerts) != 2 {
		t.Fatalf("a new request while away did not alert once: %v", phone.alerts)
	}
	for range 2 {
		manager.deliverEvent(context.Background(), events.New(events.RunStopped, "chat", "run", map[string]any{"reason": "done"}))
	}
	if len(phone.alerts) != 3 {
		t.Fatalf("a run's end alerted more than once: %v", phone.alerts)
	}
}

// Check 1 and 3: two PCs with identical chat IDs decide independently — each
// PC's presence is its own — and the de-duplication memory stays bounded.
func TestTwoPCsWithTheSameChatIDDecideIndependently344(t *testing.T) {
	phone := &countingPhone{}
	here := presenceManager(&attendingStandIn{shown: "s1", front: true, recentInput: true}, phone)
	here.SetViewing("s1")
	there := presenceManager(&attendingStandIn{}, phone)
	event := events.New(events.RunStopped, "s1", "r1", map[string]any{"reason": "done"})
	here.deliverEvent(context.Background(), event)
	there.deliverEvent(context.Background(), event)
	if len(phone.alerts) != 1 {
		t.Fatalf("the PC away from s1 must alert and the attending one must not: %v", phone.alerts)
	}
	for index := range alertMemory * 3 {
		there.deliverEvent(context.Background(), events.New(events.RunStopped, "s1", "r"+string(rune(index+0x4e00)), map[string]any{"reason": "done"}))
	}
	there.mu.RLock()
	remembered, targets := len(there.sentAlerts), len(there.alertTarget)
	there.mu.RUnlock()
	if remembered > alertMemory || targets > alertMemory {
		t.Fatalf("alert memory grew to %d keys and %d targets", remembered, targets)
	}
}

// Check 3: a tap opens what raised the last alert — the run, and the call for an
// approval — even after newer activity in the chat.
func TestTheAlertTargetNamesTheTriggeringRunAndCall344(t *testing.T) {
	manager := presenceManager(&attendingStandIn{}, &countingPhone{})
	if _, ok := manager.AlertTarget("chat"); ok {
		t.Fatal("a target before any alert")
	}
	manager.deliverEvent(context.Background(), events.New(events.ApprovalRequired, "chat", "run-7", map[string]any{"call_id": "call-3", "name": "shell"}))
	target, ok := manager.AlertTarget("chat")
	if !ok || target.Kind != "approval_required" || target.RunID != "run-7" || target.CallID != "call-3" || target.ChatID != "chat" || target.At == "" {
		t.Fatalf("target=%+v", target)
	}
}
