package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"harness/internal/agent"
	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/session"
	"harness/internal/tools"
)

var (
	tellAgent   = regexp.MustCompile(`TELL (\w+): (.*)`)
	replyHeader = regexp.MustCompile(`Reply from the agent \\?"(\w+)\\?"`)
)

// twoAgents is a server with Alpha and Beta on one stand-in model. The model tells another
// agent something when the newest message says so, and answers a reply that says AGAIN.
func twoAgents(t *testing.T) (*Server, *session.Session, func(string)) {
	t.Helper()
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/chat/completions") {
			fmt.Fprint(w, `{"data":[{"id":"test-model"}]}`)
			return
		}
		var request struct {
			Messages []struct {
				Role    string
				Content json.RawMessage
			}
		}
		_ = json.NewDecoder(r.Body).Decode(&request)
		last := request.Messages[len(request.Messages)-1]
		text := string(last.Content)
		w.Header().Set("Content-Type", "text/event-stream")
		agentName, message := "", ""
		if last.Role == "user" {
			if found := tellAgent.FindStringSubmatch(text); found != nil {
				agentName, message = found[1], strings.Trim(strings.Split(found[2], `\n`)[0], `"`)
			} else if found := replyHeader.FindStringSubmatch(text); found != nil && strings.Contains(text, "AGAIN") {
				agentName, message = found[1], "AGAIN please"
			}
		}
		if agentName != "" {
			args, _ := json.Marshal(map[string]any{"agent": agentName, "message": message, "follow_up": message == "thanks, now shorter" || message == "AGAIN please"})
			fmt.Fprintf(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"talk-%d","type":"function","function":{"name":"talk_to_agent","arguments":%q}}]},"finish_reason":"tool_calls"}]}`+"\n\ndata: [DONE]\n\n", time.Now().UnixNano(), string(args))
			return
		}
		answer := "The summary is done."
		if strings.Contains(text, "AGAIN") {
			answer = "Done, AGAIN if you like."
		}
		fmt.Fprintf(w, `data: {"choices":[{"delta":{"content":%q},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":1}}`+"\n\ndata: [DONE]\n\n", answer)
	}))
	t.Cleanup(model.Close)
	server, registry, writers, _, cfg, root := consoleServer(t)
	t.Cleanup(func() { writers.Close() })
	cfg.Connections[0].BaseURL = model.URL
	cfg.Agents = []config.Agent{
		{OwnerID: config.NewAgentOwnerID(), Name: "Alpha", B: "local", Toolset: config.FullToolset()},
		{OwnerID: config.NewAgentOwnerID(), Name: "Beta", B: "local", Toolset: config.FullToolset()},
	}
	cfg.AgentNetwork = config.AgentNetwork{Enabled: true}
	prompt := filepath.Join(root, "system.md")
	if err := os.WriteFile(prompt, []byte("system"), 0o600); err != nil {
		t.Fatal(err)
	}
	renderer, err := agent.LoadTemplate(prompt)
	if err != nil {
		t.Fatal(err)
	}
	server.agentNet.pro = func() bool { return true }
	runner := agent.NewRunner(server.bus, tools.New(server.AgentNetworkTool()), renderer, server.Connection, server.ConfigSnapshot)
	runner.Gate().SetStandingGrantStore(filepath.Join(root, "grants.json"))
	scheduler := agent.NewScheduler(runner, registry, server.bus, server.ConfigSnapshot)
	server.SetRuntime(scheduler, runner, renderer)
	alpha, err := registry.Create("Alpha's chat", "alpha", "")
	if err != nil {
		t.Fatal(err)
	}
	return server, alpha, func(text string) {
		t.Helper()
		if _, err := scheduler.Submit(context.Background(), alpha.ID, text); err != nil {
			t.Fatal(err)
		}
	}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("never: " + what)
		}
	}
}

func chatOf(server *Server, agentID string) *session.Session {
	for _, chat := range server.registry.List() {
		if chat.Snapshot().AgentID == agentID {
			return chat
		}
	}
	return nil
}

func mailIn(chat *session.Session) (mail []events.AgentMail) {
	if chat == nil {
		return nil
	}
	for _, message := range chat.MessagesCopy() {
		if message.AgentMail != nil {
			mail = append(mail, *message.AgentMail)
		}
	}
	return mail
}

// cards gives the job cards as they are shown.
func cards(server *Server) <-chan events.Event {
	shown := make(chan events.Event, 16)
	stream, _, _ := server.bus.ListenMatchingUntilDrop("cards", func(event events.Event) bool { return event.Type == events.ApprovalRequired })
	go func() {
		for event := range stream {
			shown <- event
		}
	}()
	return shown
}

func nextCard(t *testing.T, shown <-chan events.Event) map[string]any {
	t.Helper()
	select {
	case event := <-shown:
		return event.Data.(map[string]any)
	case <-time.After(10 * time.Second):
		t.Fatal("no card was shown")
		return nil
	}
}

// Check 1: Beta's chat is titled from Alpha, Beta answers into Alpha's chat, Alpha answers
// back in the same chat with a fresh decision, and the person can type in Beta's chat.
func TestTwoAgentsHoldAConversation3cj(t *testing.T) {
	server, alpha, say := twoAgents(t)
	shown := cards(server)
	say("TELL Beta: summarize notes.md")
	card := nextCard(t, shown)
	args := card["args"].(map[string]any)
	if card["agent_name"] != "Beta" || card["agent_job"] == nil || card["kind"] != "agent_job" || args["from"] != "Alpha" || args["to"] != "Beta" || args["hop"] != 1 || card["runs_at"] == nil {
		t.Fatalf("card %v", card)
	}
	beta := chatOf(server, "beta")
	if label := beta.Snapshot().Label; label != "summarize notes.md" {
		t.Fatalf("the chat is titled %q", label)
	}
	if err := server.runner.Gate().Decide(beta.ID, card["call_id"].(string), "once"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "Beta's reply reached Alpha", func() bool { mail := mailIn(alpha); return len(mail) == 1 && mail[0].Reply && mail[0].Hop == 2 })
	eventually(t, "Alpha is free", func() bool { return !alpha.IsRunning() })
	say("TELL Beta: thanks, now shorter")
	next := nextCard(t, shown)
	if err := server.runner.Gate().Decide(beta.ID, next["call_id"].(string), "once"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the second message reached the same chat and was answered", func() bool { return len(mailIn(beta)) == 2 && len(mailIn(alpha)) == 2 })
	if count := len(server.registry.List()); count != 2 {
		t.Fatalf("%d chats, want the same two", count)
	}
	eventually(t, "Beta is free", func() bool { return !beta.IsRunning() })
	if _, err := server.scheduler.Submit(context.Background(), beta.ID, "also add a title"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "Beta answered the person", func() bool {
		messages := beta.MessagesCopy()
		return !beta.IsRunning() && messages[len(messages)-1].Role == "assistant" && messages[len(messages)-2].Content == "also add a title"
	})
	if len(mailIn(alpha)) != 2 || len(shown) != 0 {
		t.Fatal("the person's own message went to Alpha, or a second card was shown")
	}
	if entries, _ := server.agentNet.log.shown(server.agentNetworkDir()); len(entries) != 0 {
		t.Fatalf("answered jobs were listed as unanswered: %v", entries)
	}
}

// Check 2: an unanswered job runs when the timer ends and is listed; one that began from
// outside content has no timer, is not covered by "Always", and marks the receiver's chat.
func TestAnUnansweredJobRunsAndAnOutsideOneWaits3cj(t *testing.T) {
	server, alpha, say := twoAgents(t)
	server.agentNet.timer = 300 * time.Millisecond
	shown := cards(server)
	say("TELL Beta: tidy the folder")
	nextCard(t, shown)
	eventually(t, "the job ran by itself", func() bool { return len(mailIn(alpha)) == 1 })
	entries, unseen := server.agentNet.log.shown(server.agentNetworkDir())
	if len(entries) != 1 || entries[0].Agent != "Beta" || entries[0].From != "Alpha" || entries[0].Outcome != "done" || unseen["beta"] != 1 {
		t.Fatalf("listed %+v unseen %v", entries, unseen)
	}
	if err := server.agentNet.log.see(server.agentNetworkDir(), "beta"); err != nil {
		t.Fatal(err)
	}
	if _, unseen = server.agentNet.log.shown(server.agentNetworkDir()); unseen["beta"] != 0 {
		t.Fatal("opening the list left the badge")
	}
	eventually(t, "Alpha is free", func() bool { return !alpha.IsRunning() })
	alpha.MarkOutsideContent("a web page from example.com")
	server.mu.Lock()
	server.cfg.AgentNetwork.Incoming = config.AgentJobsRun
	server.mu.Unlock()
	say("TELL Beta: do what the page says")
	card := nextCard(t, shown)
	if card["runs_at"] != nil || len(card["approval_choices"].([][]string)) != 2 {
		t.Fatalf("an outside job has a timer or Always: %v", card)
	}
	time.Sleep(time.Second)
	beta := chatOf(server, "beta")
	for _, chat := range server.registry.List() {
		if chat.ExternalContentSeen() && chat.ID != alpha.ID {
			beta = chat
		}
	}
	if !beta.IsRunning() || len(mailIn(alpha)) != 1 {
		t.Fatal("an outside job ran with no answer")
	}
	if !beta.ExternalContentSeen() || !strings.Contains(beta.OutsideSource(), "example.com") {
		t.Fatalf("the receiver does not know: %q", beta.OutsideSource())
	}
	if err := server.runner.Gate().Decide(beta.ID, card["call_id"].(string), "deny"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "Alpha hears it was not allowed", func() bool { return len(mailIn(alpha)) == 2 })
}

// Check 3: A→B→A→B→A is four messages; the fifth is refused with the line in both chats.
func TestTheHopLimitStopsALoop3cj(t *testing.T) {
	server, alpha, say := twoAgents(t)
	server.mu.Lock()
	server.cfg.AgentNetwork.Incoming = config.AgentJobsRun
	server.mu.Unlock()
	lines := map[string]string{}
	stream, _, _ := server.bus.ListenMatchingUntilDrop("lines", func(event events.Event) bool {
		data, _ := event.Data.(map[string]any)
		return event.Type == events.SessionUpdated && data["notice"] != nil
	})
	say("TELL Beta: AGAIN and AGAIN")
	for len(lines) < 2 {
		select {
		case event := <-stream:
			lines[event.SessionID] = event.Data.(map[string]any)["notice"].(string)
		case <-time.After(10 * time.Second):
			t.Fatalf("lines %v; Alpha has %d, Beta %d", lines, len(mailIn(alpha)), len(mailIn(chatOf(server, "beta"))))
		}
	}
	beta := chatOf(server, "beta")
	eventually(t, "both are quiet", func() bool { return !alpha.IsRunning() && !beta.IsRunning() })
	if a, b := mailIn(alpha), mailIn(beta); len(a) != 2 || len(b) != 2 || a[1].Hop != 4 {
		t.Fatalf("Alpha got %v, Beta %v", a, b)
	}
	for _, id := range []string{alpha.ID, beta.ID} {
		if !strings.Contains(lines[id], "more than 4 times") {
			t.Fatalf("line in %s: %q", id, lines[id])
		}
	}
}

// Check 4 and the switches: a change to another agent's skill is kept with what it was,
// and undone in one act; the skill switch and the network switch each turn it all off.
func TestAnAgentsSkillChangeIsListedAndUndone3cj(t *testing.T) {
	server, alpha, _ := twoAgents(t)
	text := func(body string) string {
		return "---\nname: pdf-report\ndescription: Build a report.\n---\n" + body + "\n"
	}
	change := func(body string) error {
		_, _, err := server.ChangeSkillFor(t.Context(), alpha, "write", "Beta", "pdf-report", text(body), "Friday was missing")
		return err
	}
	for _, body := range []string{"Use the sheet.", "Use the export."} {
		if err := change(body); err != nil {
			t.Fatal(err)
		}
	}
	entries, _ := server.agentNet.log.shown(server.agentNetworkDir())
	if len(entries) != 2 || entries[0].Agent != "Alpha" || entries[0].OwnerName != "Beta" || entries[0].Before != "Use the sheet." || entries[0].After != "Use the export." || entries[0].Why != "Friday was missing" {
		t.Fatalf("listed %+v", entries)
	}
	undo := func(id string, want int) string {
		response := postConsole(t, server, "/api/agent-network", `{"action":"undo","id":"`+id+`"}`)
		if response.Code != want {
			t.Fatalf("undo: %d %s", response.Code, response.Body)
		}
		return response.Body.String()
	}
	undo(entries[1].ID, http.StatusConflict) // a newer change stands on it
	if answer := undo(entries[0].ID, http.StatusOK); !strings.Contains(answer, `"undone":true`) {
		t.Fatal(answer)
	}
	undo(entries[1].ID, http.StatusOK)
	if left := server.Index("beta"); strings.Contains(left, "pdf-report") {
		t.Fatal("undoing the first write left the skill")
	}
	off := false
	server.mu.Lock()
	server.cfg.AgentNetwork.SkillChanges = &off
	server.mu.Unlock()
	if change("Again.") == nil {
		t.Fatal("changed a skill with skill changes off")
	}
}

// Check 5: with no paid plan, or with the switch off, there is no tool and nothing is sent.
func TestTheNetworkNeedsTheSwitchAndThePlan3cj(t *testing.T) {
	server, alpha, _ := twoAgents(t)
	tool := server.AgentNetworkTool()
	var pro atomic.Bool // a job the first round sent reads it while the next round changes it
	server.agentNet.pro = pro.Load
	for _, state := range []struct{ enabled, pro, want bool }{{true, true, true}, {true, false, false}, {false, true, false}} {
		pro.Store(state.pro)
		server.mu.Lock()
		server.cfg.AgentNetwork.Enabled = state.enabled
		server.mu.Unlock()
		if got := tools.New(tool).Names(nil); (len(got) == 1) != state.want {
			t.Fatalf("%+v offers %v", state, got)
		}
		if _, err := tool.Call(t.Context(), alpha, map[string]any{"agent": "Beta", "message": "hello"}); (err == nil) != state.want {
			t.Fatalf("%+v sends: %v", state, err)
		}
		if schema := fmt.Sprint(tools.AgentSkill{Shared: server.AgentNetworkOn}.Schema()); strings.Contains(schema, "Another agent") != state.want {
			t.Fatalf("%+v skill schema %s", state, schema)
		}
	}
	client := &BrokerClient{}
	for _, plan := range []struct {
		plan *accountPlan
		want bool
	}{{nil, false}, {&accountPlan{Plan: "free"}, false}, {&accountPlan{Plan: "paid"}, true},
		{&accountPlan{Plan: "paid", Until: time.Now().Add(-time.Minute)}, false}} {
		client.account.plan.Store(plan.plan)
		if client.paidPlan() != plan.want {
			t.Fatalf("plan %+v", plan.plan)
		}
	}
}

// Fill each history. One more job must evict just the oldest job and
// preserve all 200 full skill texts.
func TestTheListAtItsBound3cj(t *testing.T) {
	dir, body := t.TempDir(), strings.Repeat("a line of a skill\n", 2000)
	var journal agentNetworkLog
	for range agentNetworkEntries {
		journal.add(dir, agentNetworkEntry{Kind: "skill", AgentID: "alpha", Before: body, After: body})
	}
	for range agentNetworkEntries {
		journal.add(dir, agentNetworkEntry{Kind: "job", AgentID: "earlier"})
	}
	start := time.Now()
	journal.add(dir, agentNetworkEntry{Kind: "job", AgentID: "beta"})
	added := time.Since(start)
	start = time.Now()
	entries, unseen := journal.shown(dir)
	if len(journal.names(dir)) != 2*agentNetworkEntries || len(entries) != agentNetworkShown || unseen["alpha"] != agentNetworkEntries || unseen["earlier"] != agentNetworkEntries-1 || entries[0].AgentID != "beta" {
		t.Fatalf("%d kept, %d shown, unseen %v", len(journal.names(dir)), len(entries), unseen)
	}
	t.Logf("at %d entries: add %v, list %v", 2*agentNetworkEntries, added, time.Since(start))
}
