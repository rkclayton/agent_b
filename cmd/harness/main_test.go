package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"harness/internal/agent"
	"harness/internal/chatstore"
	"harness/internal/config"
	"harness/internal/credential"
	"harness/internal/cron"
	"harness/internal/events"
	"harness/internal/projection"
	"harness/internal/session"
	"harness/internal/tools"
	webserver "harness/internal/web"
)

type recordedHostWindowActions struct{ action func(string, string) bool }

func scheduledFixture(t *testing.T, modelURL string) (*scheduledRuns, string) {
	t.Helper()
	root := t.TempDir()
	runs, _, _ := scheduledFixtureOnDisk(t, modelURL, root, false)
	return runs, root
}

func scheduledFixtureOnDisk(t *testing.T, modelURL, root string, restore bool) (*scheduledRuns, *events.Writers, *projection.Store) {
	t.Helper()
	cfg := config.Defaults(root)
	cfg.Approval.Mode, cfg.Context.Accounting = config.ApprovalModeOff, "estimated"
	cfg.Connections[0].BaseURL = modelURL
	cfg.Connections[0].Model = "fixture"
	cfg.Connections[0].Context.NCtx = 32768
	cfg.Connections[0].Capabilities.ToolCalls = true
	cfg.Connections[0].Capabilities.Streaming = true
	if executable, err := exec.LookPath("pwsh"); err == nil {
		cfg.Shell.Command[0] = executable
	}
	connection := func(id string) (*config.Connection, bool) { return cfg.Connection(id) }
	settings := func() config.Config { return cfg }
	bus := events.NewBus()
	writers, err := events.NewWriters(filepath.Join(root, "logs"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writers.Close() })
	projector := projection.NewStore()
	bus.SetDurableSink(retainedSink(writers), projector.Apply, projector.MarkStale)
	registry := session.NewRegistry(bus, writers, connection, 0, settings)
	registry.SetProfileRoot(root)
	promptPath := filepath.Join(root, "prompt.txt")
	if err := os.WriteFile(promptPath, []byte("Work on the test fixture. {{tools}}"), 0o600); err != nil {
		t.Fatal(err)
	}
	prompt, err := agent.LoadTemplate(promptPath)
	if err != nil {
		t.Fatal(err)
	}
	runner := agent.NewRunner(bus, tools.New(tools.NewShell(cfg.Shell)), prompt, connection, settings)
	scheduler := agent.NewScheduler(runner, registry, bus, settings)
	if restore {
		loaded, floor, err := restoreRetainedChats(writers, registry, bus, 0, projector)
		if err != nil || len(loaded) != 0 || len(registry.ListEntries()) != 1 {
			t.Fatalf("restore must register the job chat without loading it: loaded %d; entries %d; %v", len(loaded), len(registry.ListEntries()), err)
		}
		runner.ReserveIDs(floor)
		scheduler.ReserveIDs(floor)
	}
	web := webserver.New(&cfg, filepath.Join(root, "harness.json"), "", webserver.RuntimeRoots{Data: root, Profile: root, Workspace: root}, bus)
	web.SetRegistry(registry)
	web.SetProjection(projector, writers)
	t.Cleanup(web.Close)
	return &scheduledRuns{profile: root, cfg: settings, registry: registry, scheduler: scheduler, bus: bus, web: web}, writers, projector
}

func TestIssuedIDsSurviveDeleteAllAndRestart32p(t *testing.T) {
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"fixture answer"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
	}))
	defer model.Close()
	root := t.TempDir()
	runs, writers, _ := scheduledFixtureOnDisk(t, model.URL, root, false)
	createAndRun := func(runs *scheduledRuns, wantChat, wantRun string) *session.Session {
		t.Helper()
		cfg := runs.cfg()
		item, err := runs.registry.Create("fixture", cfg.DefaultAgentID(), "")
		if err != nil {
			t.Fatal(err)
		}
		result, err := runs.scheduler.Submit(context.Background(), item.ID, "fixture question")
		if err != nil || item.ID != wantChat || result.RunID != wantRun {
			t.Fatalf("allocated %s/%s, want %s/%s (%v)", item.ID, result.RunID, wantChat, wantRun, err)
		}
		for deadline := time.Now().Add(5 * time.Second); item.IsRunning(); time.Sleep(time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal("run did not finish")
			}
		}
		return item
	}
	for i, id := range []string{"main", "s2", "s3"} {
		createAndRun(runs, id, fmt.Sprintf("r%d", i+1))
	}
	for _, item := range runs.registry.ListEntries() {
		if err := runs.web.DeleteChatHeadless(item.ID); err != nil {
			t.Fatal(err)
		}
	}
	if err := writers.Close(); err != nil {
		t.Fatal(err)
	}
	newRuns, newWriters, _ := scheduledFixtureOnDisk(t, model.URL, root, false)
	kept := createAndRun(newRuns, "s4", "r4")
	if err := newWriters.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, "issued-ids.json")); err != nil {
		t.Fatal(err)
	}
	lastRuns, lastWriters, projector := scheduledFixtureOnDisk(t, model.URL, root, false)
	restored, floor, err := restoreRetainedChats(lastWriters, lastRuns.registry, lastRuns.bus, 0, projector)
	if err != nil || len(restored) != 1 || restored[0].ID != kept.ID {
		t.Fatalf("restored %v, %v", restored, err)
	}
	lastRuns.scheduler.ReserveIDs(floor)
	createAndRun(lastRuns, "s5", fmt.Sprintf("r%d", floor+1))
}

func TestScheduledModelWaitAndShutdownReplay2zj(t *testing.T) {
	for _, scenario := range []string{"loads-after-25-minutes", "never-answers", "application-closes"} {
		t.Run(scenario, func(t *testing.T) {
			entered, answer, finish := make(chan struct{}, 1), make(chan struct{}), make(chan struct{})
			model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.URL.Path != "/v1/chat/completions" {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				_, _ = io.Copy(io.Discard, req.Body)
				select {
				case entered <- struct{}{}:
				default:
				}
				select {
				case <-req.Context().Done():
					return
				case <-finish:
					return
				case <-answer:
				}
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Fixture answered.\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
			}))
			defer model.Close()
			defer close(finish)
			runs, root := scheduledFixture(t, model.URL)
			first, reset := make(chan time.Duration, 1), make(chan time.Duration, 1)
			ticks := make(chan time.Time, 1)
			runs.timer = func(duration time.Duration) scheduledAlarm {
				first <- duration
				return scheduledAlarm{expired: ticks, reset: func(d time.Duration) bool { reset <- d; return true }, stop: func() bool { return true }}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			result := make(chan cron.Result, 1)
			go func() { result <- runs.run(ctx, cron.Job{Name: "fixture job", Prompt: "Use the fixture model."}) }()
			select {
			case <-entered:
			case <-ctx.Done():
				t.Fatal("scheduled model never received the request")
			}
			limit := <-first
			if limit != 30*time.Minute {
				t.Fatalf("model wait timer=%v", limit)
			}
			advance := func(elapsed time.Duration) {
				if elapsed >= limit {
					ticks <- time.Unix(0, 0).Add(elapsed)
				}
			}
			switch scenario {
			case "loads-after-25-minutes":
				advance(25 * time.Minute)
				close(answer)
			case "never-answers":
				advance(30 * time.Minute)
			default:
				cancel()
			}
			select {
			case got := <-result:
				switch scenario {
				case "loads-after-25-minutes":
					if got.Failed || got.Answer != "Fixture answered." || len(reset) != 1 || <-reset != 20*time.Minute {
						t.Fatalf("late load result=%+v", got)
					}
				case "never-answers":
					if !got.Failed || !got.Retryable || !strings.HasPrefix(got.Failure, scheduledNoAnswer) { // item 355: plain words
						t.Fatalf("unavailable result=%+v", got)
					}
				default:
					item, ok := runs.registry.Get(got.ChatID)
					if !got.Interrupted || !ok || item.Snapshot().Run.LastStopReason != "cron_shutdown" {
						t.Fatalf("shutdown result=%+v", got)
					}
					now := time.Now()
					clock := func() time.Time { return now }
					manager := cron.New(root, clock, func(context.Context, cron.Job) cron.Result { return got })
					created, err := manager.Apply(context.Background(), cron.Args{Action: "create", Schedule: "in 1h", Prompt: "fixture"})
					if err != nil {
						t.Fatal(err)
					}
					now = created.Job.Next
					if err := manager.Tick(context.Background()); err != nil {
						t.Fatal(err)
					}
					calls := 0
					manager = cron.New(root, clock, func(context.Context, cron.Job) cron.Result { calls++; return cron.Result{Answer: "ready"} })
					for i := 0; i < 2; i++ {
						if err := manager.Tick(context.Background()); err != nil {
							t.Fatal(err)
						}
					}
					if calls != 1 || len(manager.Jobs()) != 0 {
						t.Fatalf("restart calls=%d remaining=%d", calls, len(manager.Jobs()))
					}
				}
			case <-time.After(5 * time.Second):
				t.Fatal("scheduled run did not reach its result")
			}
		})
	}
}

func TestScheduledFinalFailurePublishesOneNotice2zj(t *testing.T) {
	now, attempts := time.Now(), 0
	runs := &scheduledRuns{bus: events.NewBus()}
	stream, unsubscribe := runs.bus.Subscribe()
	defer unsubscribe()
	manager := cron.New(t.TempDir(), func() time.Time { return now }, func(context.Context, cron.Job) cron.Result {
		attempts++
		return cron.Result{Failed: true, Retryable: true, Failure: "model unavailable", Answer: "fixture reply"}
	})
	manager.SetHooks(nil, runs.finish)
	created, err := manager.Apply(context.Background(), cron.Args{Action: "create", Name: "fixture job", Schedule: "every 2h", Deliver: "origin", Prompt: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	now = created.Job.Next
	for index, delay := range []time.Duration{0, 5 * time.Minute, 15 * time.Minute, 30 * time.Minute} {
		now = now.Add(delay)
		if err := manager.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
		if attempts != index+1 {
			t.Fatalf("after %v, attempts=%d", delay, attempts)
		}
		if index < 3 && len(stream) != 0 {
			t.Fatalf("notified after attempt %d", attempts)
		}
	}
	if len(stream) != 1 {
		t.Fatalf("final notices=%d", len(stream))
	}
	item := <-stream
	data, _ := item.Data.(map[string]any)
	if item.Type != events.ScheduledFinished || data["scheduled_job"] != "fixture job" || data["reason"] != "failed" || data["scheduled_answer"] != nil {
		t.Fatalf("notice=%+v", item)
	}
}

func TestStartupServesTheWindowBeforeChatStateIsReady(t *testing.T) {
	ready := make(chan struct{})
	handler := startupHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}), ready)
	for _, path := range []string{"/chat", "/static/js/build-check.js", "/api/browser-session", "/api/agents"} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != http.StatusNoContent {
			t.Fatalf("%s returned %d before restore", path, w.Code)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/api/state", nil)
	handler.ServeHTTP(w, r.WithContext(ctx))
	if w.Code == http.StatusNoContent {
		t.Fatal("state reached the application handler before restore")
	}
	close(ready)
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != http.StatusNoContent {
		t.Fatalf("state returned %d after restore", w.Code)
	}
}

func TestScheduledShellStartsInTheCollisionResolvedFolder2zj(t *testing.T) {
	if _, err := exec.LookPath("pwsh"); err != nil && runtime.GOOS != "windows" {
		t.Skip("PowerShell is required for the shell fixture")
	}
	var requests atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		if requests.Add(1) == 1 {
			fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"shell-fixture","type":"function","function":{"name":"shell","arguments":"{\"command\":\"Set-Content -LiteralPath fixture-output -Value ready\"}"}}]},"finish_reason":"tool_calls"}]}`+"\n\ndata: [DONE]\n\n")
			return
		}
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Fixture answered.\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer model.Close()
	runs, root := scheduledFixture(t, model.URL)
	parent := filepath.Join(root, "chats", "Scheduled")
	original, err := chatstore.New(parent).Create("main", "fixture job", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	got := runs.run(ctx, cron.Job{Name: "fixture job", Prompt: "Use the shell on the test fixture."})
	item, ok := runs.registry.Get(got.ChatID)
	if got.Failed || !ok || filepath.Dir(item.Snapshot().Workspace) != parent || item.Snapshot().Workspace == original {
		t.Fatalf("schedule=%+v", got)
	}
	result, err := os.ReadFile(filepath.Join(item.Snapshot().Workspace, "fixture-output"))
	if err != nil || strings.TrimSpace(string(result)) != "ready" {
		t.Fatalf("shell fixture=%q err=%v", result, err)
	}
}

func TestStartupProtectsADeferredFolderUsedByAnotherChat32m(t *testing.T) {
	runs, writers, _ := scheduledFixtureOnDisk(t, "http://127.0.0.1:1", t.TempDir(), false)
	store := chatstore.New(writers.ChatDir())
	created := time.Now().UTC()
	folder, err := store.Create("deleted-fixture", "Deferred folder", created)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(folder, "keep.txt")
	if err := os.WriteFile(file, []byte("shared on restart"), 0o600); err != nil {
		t.Fatal(err)
	}
	if finish, err := store.PrepareFolderDeletion(folder, "deleted-fixture", created); err != nil || finish == nil {
		t.Fatalf("defer folder deletion: %v", err)
	}
	chat, err := runs.registry.Create("Keep this chat", runs.cfg().DefaultAgentID(), folder)
	if err != nil {
		t.Fatal(err)
	}
	journals, err := writers.DurableChatPaths()
	if err != nil {
		t.Fatal(err)
	}
	result, err := store.Cleanup(map[string]bool{chat.ID: true}, retainedFolderProtection(writers, journals))
	if err != nil || result.Removed != 0 || len(result.Protected) != 1 {
		t.Fatalf("startup cleanup: %+v, %v", result, err)
	}
	if body, err := os.ReadFile(file); err != nil || string(body) != "shared on restart" {
		t.Fatalf("retained workspace changed: %q, %v", body, err)
	}
}

func TestScheduledRunFindsItsEndingAfterEventPressure32j(t *testing.T) {
	for attempt := range 21 {
		if !t.Run(fmt.Sprint(attempt+1), func(t *testing.T) {
			forceDrop := attempt == 20
			respond, stopped := make(chan struct{}), make(chan struct{}, 1)
			model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				select {
				case <-respond:
				case <-req.Context().Done():
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Fixture answer.\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
			}))
			defer model.Close()
			runs, _ := scheduledFixture(t, model.URL)
			var drops atomic.Int32
			runs.bus.SetObserver(func(event events.Event) {
				if event.Type == events.RunStopped && event.RunID != "stale" {
					select {
					case stopped <- struct{}{}:
					default:
					}
				}
				if event.Type == events.SubscriberDropped {
					drops.Add(1)
				}
			})
			runs.timer = func(time.Duration) scheduledAlarm {
				var ownChat string
				for _, chat := range runs.registry.List() {
					if chat.Origin == "scheduled" {
						ownChat = chat.ID
						break
					}
				}
				if ownChat == "" {
					t.Error("scheduled fixture chat is missing")
				}
				flood := func() {
					for range 2000 {
						runs.bus.PublishTransient(events.New(events.ModelProgress, "other-fixture", "other-run", nil))
						runs.bus.PublishTransient(events.New(events.ModelProgress, ownChat, "fixture-run", nil))
					}
				}
				flood()
				if forceDrop {
					for range 129 {
						runs.bus.PublishTransient(events.New(events.RunStopped, ownChat, "stale", nil))
					}
				}
				close(respond)
				select {
				case <-stopped:
				case <-time.After(500 * time.Millisecond):
					t.Error("the fixture run did not stop")
				}
				flood()
				alarm := newScheduledAlarm(10 * time.Millisecond)
				alarm.reset = func(time.Duration) bool { return true }
				return alarm
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			result := runs.run(ctx, cron.Job{Name: "Fixture", Prompt: "Give the fixture answer."})
			if result.Failed || result.Answer != "Fixture answer." || (drops.Load() > 0) != forceDrop {
				t.Fatalf("scheduled result=%+v, event drops=%d", result, drops.Load())
			}
		}) {
			break
		}
	}
}

func TestSkillsMasterRejectsScheduledRequirementsBeforeExecution(t *testing.T) {
	cfg := config.Defaults(t.TempDir())
	cfg.Agents[0].SkillsDisabled = true
	runs := &scheduledRuns{profile: t.TempDir(), cfg: func() config.Config { return cfg }}
	result := runs.run(t.Context(), cron.Job{Name: "Fixture job", Skills: []string{"report"}})
	if !result.Failed || result.Retryable || result.ChatID != "" || result.Failure != config.SkillsDisabledMessage {
		t.Fatalf("scheduled outcome=%+v", result)
	}
}

func TestScheduledJobShowsOnlyItsAsk327(t *testing.T) {
	var requests atomic.Int32
	var fixture atomic.Pointer[scheduledRuns]
	modelInputs := make(chan string, 1)
	answers := []string{"First answer", "[SILENT] Second answer", "Third answer", "After restart"}
	for len(answers) < 51 {
		answers = append(answers, fmt.Sprintf("Later answer %d", len(answers)+1))
	}
	deleteAt := len(answers)
	answers = append(answers, "After deletion")
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/v1/chat/completions" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var body struct {
			Messages []struct{ Role, Content string }
		}
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		var user []string
		for _, message := range body.Messages {
			if message.Role == "user" {
				user = append(user, message.Content)
			}
		}
		index := int(requests.Add(1)) - 1
		if index >= len(answers) {
			t.Error("unexpected completion request")
			return
		}
		if index == 2 {
			for _, item := range fixture.Load().registry.List() {
				if item.IsRunning() {
					workspace, _ := item.WorkspaceLocation()
					if err := os.WriteFile(filepath.Join(workspace, "fixture-output.txt"), []byte("run output"), 0600); err != nil {
						t.Error(err)
					}
				}
			}
		}
		modelInputs <- strings.Join(user, "\n--- next message ---\n")
		content, _ := json.Marshal(answers[index])
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%s},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n", content)
	}))
	defer model.Close()
	root := t.TempDir()
	runs, writers, projector := scheduledFixtureOnDisk(t, model.URL, root, false)
	fixture.Store(runs)
	skill := filepath.Join(root, "skills", "fixture", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(skill), 0700); err != nil {
		t.Fatal(err)
	}
	const embedded = "A private fixture skill instruction."
	if err := os.WriteFile(skill, []byte("---\nname: fixture\ndescription: Local fixture.\n---\n"+embedded), 0600); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	manager := cron.New(root, func() time.Time { return now }, runs.run)
	manager.SetHooks(nil, runs.finish)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	job, err := manager.Apply(ctx, cron.Args{Action: "create", Name: "Fixture job", Schedule: "every 12h", Prompt: "Daily fixture prompt.", Skills: []string{"fixture"}})
	if err != nil {
		t.Fatal(err)
	}
	var chatID string
	for index, answer := range answers {
		if index == 3 {
			view, found := projector.CurrentChat(chatID, true)
			if !found {
				t.Fatal("expected a projected job chat")
			}
			view.LogPath = filepath.Join(root, "chats", chatID+".jsonl")
			if err := writeRetainedList(writers, view); err != nil {
				t.Fatal(err)
			}
			runs.web.Close()
			if err := writers.Close(); err != nil {
				t.Fatal(err)
			}
			runs, _, projector = scheduledFixtureOnDisk(t, model.URL, root, true)
			fixture.Store(runs)
			manager = cron.New(root, func() time.Time { return now }, runs.run)
			manager.SetHooks(nil, runs.finish)
		}
		if index == deleteAt {
			if err := runs.web.DeleteChatHeadless(chatID); err != nil {
				t.Fatal(err)
			}
		}
		now = now.Add(time.Second)
		if _, err := manager.Apply(ctx, cron.Args{Action: "run", JobID: job.Job.ID}); err != nil {
			t.Fatal(err)
		}
		var sentText string
		select {
		case input := <-modelInputs:
			sentText = input
			if !strings.Contains(input, embedded) || !strings.Contains(input, "SKILL.md: "+filepath.ToSlash(skill)) || !strings.HasSuffix(input, "Daily fixture prompt.") || strings.Contains(input, "--- next message ---") {
				t.Errorf("run %d model input = %q", index+1, input)
			}
		default:
			t.Fatalf("run %d model never got the ask", index+1)
		}
		items := runs.registry.List()
		var shown []string
		for _, item := range items {
			var newestAsk string
			for _, message := range item.MessagesCopy() {
				if message.Role == "user" {
					shown = append(shown, message.Content)
					newestAsk = message.ID
				}
			}
			if index != 1 {
				stored, err := writers.ReadScheduledText(item.ID, newestAsk)
				if err != nil || stored != sentText {
					t.Errorf("run %d sent text = %q, want %q: %v", index+1, stored, sentText, err)
				}
			}
		}
		folders, err := os.ReadDir(filepath.Join(root, "chats", "Scheduled"))
		if err != nil {
			t.Fatal(err)
		}
		outputs, err := os.ReadDir(filepath.Join(root, "cron", "output", job.Job.ID))
		if err != nil || len(outputs) != index+1 {
			t.Fatalf("run %d saved output: %v, %v", index+1, outputs, err)
		}
		saved, err := os.ReadFile(filepath.Join(root, "cron", "output", job.Job.ID, outputs[index].Name()))
		if err != nil || strings.TrimSpace(string(saved)) != answer {
			t.Errorf("run %d saved answer = %q, %v", index+1, saved, err)
		}
		if index < 4 || index >= deleteAt-1 {
			t.Logf("run %d: chats=%d, folders=%d, outputs=%d, shown asks=%d", index+1, len(items), len(folders), len(outputs), len(shown))
		}
		if index == 1 && (len(items) != 1 || len(folders) != 1) {
			t.Error("silent run left its own chat or folder")
		}
		for _, ask := range shown {
			if ask != "Fixture job\n\nDaily fixture prompt." {
				t.Errorf("run %d shown ask = %q", index+1, ask)
			}
		}
		if index == 1 && len(shown) != 1 {
			t.Error("silent run changed the chat")
		}
		if len(items) != 1 || len(folders) != 1 {
			t.Errorf("run %d: expected one job chat and folder", index+1)
			continue
		}
		if index == 0 {
			chatID = items[0].ID
		} else if index == deleteAt {
			if items[0].ID == chatID {
				t.Fatal("deleting the job chat must cause a new chat")
			}
		} else if items[0].ID != chatID {
			t.Errorf("run %d: retained chat changed to %s", index+1, items[0].ID)
		}
		var replies []string
		for _, message := range items[0].MessagesCopy() {
			if message.Role == "assistant" {
				replies = append(replies, message.Content)
			}
		}
		want := []string{answers[0]}
		if index >= 2 {
			want = append(want, answers[2:index+1]...)
		}
		if index == deleteAt {
			want = []string{answer}
		}
		if strings.Join(replies, "\n") != strings.Join(want, "\n") || len(shown) != len(want) {
			t.Errorf("run %d: asks %q, replies %q, expected replies %q", index+1, shown, replies, want)
		}
		views, err := projector.Snapshot(projector.Sources())
		if err != nil {
			t.Fatal(err)
		}
		view, found := views[items[0].ID]
		var projected []string
		sentRows := 0
		for _, entry := range view.Chat {
			if entry.Type == "agent" && entry.Text != "" {
				projected = append(projected, entry.Text)
			}
			if entry.Type == "user" && entry.ScheduledTextAvailable {
				sentRows++
			}
		}
		if !found || strings.Join(projected, "\n") != strings.Join(want, "\n") {
			t.Errorf("run %d projected replies %q, expected %q", index+1, projected, want)
		}
		if sentRows != len(want) {
			t.Errorf("run %d projected %d sent-text receipts, expected %d", index+1, sentRows, len(want))
		}
		if index == 2 {
			workspace, _ := items[0].WorkspaceLocation()
			artifacts, err := filepath.Glob(filepath.Join(workspace, "run-*", "workspace", "fixture-output.txt"))
			if err != nil || len(artifacts) != 1 {
				t.Fatalf("retained workspaces: %v, %v", artifacts, err)
			}
			raw, err := os.ReadFile(artifacts[0])
			if err != nil || string(raw) != "run output" {
				t.Fatalf("retained run output: %q, %v", raw, err)
			}
			query := fmt.Appendf(nil, `{"v":1,"kind":"request","id":"fixture-open","route":"chat.open","body":{"session_id":%q}}`, chatID)
			response := runs.web.DispatchAppMessage("fixture", query)
			if !bytes.Contains(response, []byte(`"status":200`)) || !bytes.Contains(response, []byte(answers[2])) ||
				bytes.Contains(response, []byte(embedded)) || bytes.Contains(response, []byte(answers[1])) {
				t.Errorf("phone job snapshot did not contain exactly the public job turns: %s", response)
			}
			replyID := "scheduled-reply-r3"
			runs.bus.Publish(events.New(events.MessageUpdated, chatID, "", map[string]any{"id": replyID, "patch": map[string]any{"elided": true}}))
			history, err := writers.ResolveHistory(chatID, replyID)
			if err != nil || !history.Found || history.Message.Content != answers[2] {
				t.Errorf("indexed scheduled reply = %q, %v", history.Message.Content, err)
			}
			page, err := writers.ReadChatHistory(chatID, answers[2], 0, 10)
			if err != nil || page.Total != 1 || len(page.Entries) != 1 || page.Entries[0].ID != replyID {
				t.Errorf("scheduled reply search page = %+v, %v", page, err)
			}
		}
	}
}

func TestIdleRetainedChatsDeferOperationalRestore328(t *testing.T) {
	root := t.TempDir()
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, req)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Phone reply.\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer model.Close()
	cfg := config.Defaults(root)
	cfg.Connections[0].BaseURL, cfg.Connections[0].Model = model.URL, "fixture"
	cfg.Connections[0].Capabilities.Streaming, cfg.Connections[0].Capabilities.ToolCalls = true, true
	cfg.Connections[0].Context.NCtx = 32768
	cfg.Context.Accounting = "estimated"
	settings := func() config.Config { return cfg }
	connection := func(id string) (*config.Connection, bool) { return cfg.Connection(id) }
	logs := filepath.Join(root, "logs")
	open := func() (*events.Writers, *events.Bus, *session.Registry, *projection.Store) {
		writers, err := events.NewWriters(logs)
		if err != nil {
			t.Fatal(err)
		}
		bus, projector := events.NewBus(), projection.NewStore()
		bus.SetDurableSink(retainedSink(writers), projector.Apply, projector.MarkStale)
		registry := session.NewRegistry(bus, writers, connection, 0, settings)
		registry.SetProfileRoot(root)
		return writers, bus, registry, projector
	}
	writers, bus, registry, projector := open()
	for run := 1; run <= 4; run++ {
		item, err := registry.Create(fmt.Sprintf("fixture %d", run), cfg.DefaultAgentID(), root)
		if err != nil {
			t.Fatal(err)
		}
		message := events.Message{ID: fmt.Sprintf("m-%d", 4000+run), Role: "user", Content: fmt.Sprintf("Retained ask %d", run)}
		item.Append(message)
		bus.Publish(events.New(events.MessageAppended, item.ID, "", map[string]any{"message": message}))
	}
	if err := writers.Close(); err != nil {
		t.Fatal(err)
	}

	writers, bus, registry, projector = open()
	backfill, _, err := restoreRetainedChats(writers, registry, bus, 0, projector)
	if err != nil || len(backfill) != 4 {
		t.Fatalf("legacy backfill: %d, %v", len(backfill), err)
	}
	queued := backfill[0].ID
	bus.Publish(events.New(events.MessageQueued, queued, "", map[string]any{"message_id": backfill[0].MessagesCopy()[0].ID, "position": 1}))
	if err := writers.Close(); err != nil {
		t.Fatal(err)
	}

	writers, bus, registry, projector = open()
	defer writers.Close()
	restored, floor, err := restoreRetainedChats(writers, registry, bus, 0, projector)
	if err != nil || len(restored) != 1 || restored[0].ID != queued || floor < 4004 {
		t.Fatalf("startup must recover only changed queued chat %s, got %d, floor %d, error %v", queued, len(restored), floor, err)
	}
	if got := len(registry.ListEntries()); got != 4 {
		t.Fatalf("metadata has %d chats", got)
	}
	list, _, stop, err := projector.SubscribeList(projector.Sources())
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	if len(list) != 4 || len(registry.List()) != 1 {
		t.Fatalf("listing projected %d chats and loaded %d", len(list), len(registry.List()))
	}

	var remaining []string
	for _, row := range registry.ListEntries() {
		if row.ID != queued {
			remaining = append(remaining, row.ID)
		}
	}
	web := webserver.New(&cfg, filepath.Join(root, "harness.json"), "", webserver.RuntimeRoots{Data: root, Profile: root, Workspace: root}, bus)
	defer web.Close()
	web.SetRegistry(registry)
	web.SetProjection(projector, writers)
	promptPath := filepath.Join(root, "prompt.txt")
	if err := os.WriteFile(promptPath, []byte("Fixture instructions. {{tools}}"), 0600); err != nil {
		t.Fatal(err)
	}
	prompt, err := agent.LoadTemplate(promptPath)
	if err != nil {
		t.Fatal(err)
	}
	runner := agent.NewRunner(bus, tools.New(tools.NewShell(cfg.Shell)), prompt, connection, settings)
	scheduler := agent.NewScheduler(runner, registry, bus, settings)
	runner.ReserveIDs(floor)
	scheduler.ReserveIDs(floor)
	if got := scheduler.RestoreQueue(restored[0]); got != 1 {
		t.Fatalf("restored queue has %d messages", got)
	}
	web.SetRuntime(scheduler, runner, prompt)
	dispatch := func(id, route, sessionID string) []byte {
		body := map[string]string{"session_id": sessionID}
		if route == "message" {
			body["text"] = "Send to a deferred chat."
		}
		unit, err := json.Marshal(map[string]any{"v": 1, "kind": "request", "id": id, "route": route, "body": body})
		if err != nil {
			t.Fatal(err)
		}
		return web.DispatchAppMessage("fixture", unit)
	}
	openAnswer := dispatch("open", "chat.open", remaining[0])
	if !bytes.Contains(openAnswer, []byte("\"status\":200")) || !bytes.Contains(openAnswer, []byte("Retained ask")) || len(registry.List()) != 1 {
		t.Fatalf("phone open did not return the selected transcript without an operational restore: %s", openAnswer)
	}
	if _, found := writers.SessionCursor(remaining[0]); found {
		t.Fatal("opening the retained transcript created an operational journal")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	stream := bus.Listen(ctx, "deferred submit fixture")
	reply := dispatch("send", "message", remaining[1])
	if !bytes.Contains(reply, []byte("\"status\":200")) && !bytes.Contains(reply, []byte("\"status\":202")) {
		t.Fatalf("phone submit did not find the deferred chat: %s", reply)
	}
	for event := range stream {
		if event.SessionID == remaining[1] && event.Type == events.RunStopped {
			item, _ := registry.Get(remaining[1])
			messages := item.MessagesCopy()
			if len(messages) < 3 || messages[len(messages)-1].Content != "Phone reply." || len(registry.List()) != 2 {
				t.Fatalf("phone submit did not append the reply to the selected history: %+v", messages)
			}
			return
		}
	}
	t.Fatal("deferred phone submit did not finish")
}

func TestAnUnchangedInvalidChatIsReportedOnce2zf(t *testing.T) {
	logs := filepath.Join(t.TempDir(), "logs")
	cfg := config.Defaults(t.TempDir())
	var journal string
	seed := func(created string) []byte {
		event := events.New(events.SessionCreated, "s1", "", map[string]any{"session": map[string]any{"id": "s1", "agent_id": cfg.DefaultAgentID(), "created_at": created, "run": map[string]any{"status": "idle"}}})
		event.Raw = "old diagnostic data"
		body, err := json.Marshal(event)
		if err != nil {
			t.Fatal(err)
		}
		return append(body, '\n')
	}
	original := seed("")
	for start := 0; start < 4; start++ {
		writers, err := events.NewWriters(logs)
		if err != nil {
			t.Fatal(err)
		}
		journal = filepath.Join(writers.ChatDir(), "s1.jsonl")
		if start == 0 || start == 3 {
			body := original
			if start == 3 {
				body = seed("2026-10-02T12:00:00Z")
			}
			if err := os.WriteFile(journal, body, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		bus := events.NewBus()
		failures := 0
		bus.SetDurableSink(func(event events.Event) (events.LogCursor, error) {
			if event.Type == events.SessionRestoreFailed {
				failures++
			}
			return writers.WriteRecord(event)
		}, nil, nil)
		registry := session.NewRegistry(bus, writers, func(id string) (*config.Connection, bool) { return cfg.Connection(id) }, 40, func() config.Config { return cfg })
		chats, _, err := restoreRetainedChats(writers, registry, bus, 0)
		if err != nil || (failures == 1) != (start == 0) || failures > 1 || (len(chats) == 1) != (start == 3) {
			t.Fatalf("start %d: chats=%d failures=%d err=%v", start, len(chats), failures, err)
		}
		if err := writers.Close(); err != nil {
			t.Fatal(err)
		}
		if start < 3 {
			got, err := os.ReadFile(journal)
			if err != nil || !bytes.Equal(got, original) {
				t.Fatalf("start %d changed the unreadable journal: %v", start, err)
			}
		}
	}
}

func (r *recordedHostWindowActions) SetHostWindowAction(action func(string, string) bool) {
	r.action = action
}

func TestBackgroundLaunchesReceiveLaterWindowActions2t2(t *testing.T) {
	for _, launch := range []string{"installer restart: -Detached -NoBrowser -NoPause", "sign-in start: -AtLogon -Detached -NoBrowser -NoPause"} {
		t.Run(launch, func(t *testing.T) {
			server := &recordedHostWindowActions{}
			attachHostWindowActions(server)
			if server.action == nil {
				t.Fatal("a background-started server has no action for the window a later launch opens")
			}
		})
	}
}

func TestStartupDoesNotCreateAChatWithoutAnOperatorAction2qd(t *testing.T) {
	source, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(source), `registry.Create("main", mainAgentID, "")`) {
		t.Fatal("startup still creates a chat when no retained chat is open")
	}
}

func TestStartupRestoresMarkedChatAndKeepsArchiveMark2xt(t *testing.T) {
	root, workspace := t.TempDir(), t.TempDir()
	logs := filepath.Join(root, "logs")
	writers, err := events.NewWriters(logs)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Defaults(workspace)
	connection := &cfg.Connections[0]
	bus := events.NewBus()
	bus.SetDurableSink(writers.WriteRecord, nil, nil)
	registry := session.NewRegistry(bus, writers, func(id string) (*config.Connection, bool) { return connection, id == connection.ID }, 40, func() config.Config { return cfg })
	registry.SetProfileRoot(root)
	chat, err := registry.Create("kept name", cfg.DefaultAgentID(), "")
	if err != nil {
		t.Fatal(err)
	}
	chat.NamePinned = true
	bus.Publish(events.New(events.MessageAppended, chat.ID, "", map[string]any{"message": events.Message{ID: "m1", Role: "user", Category: "history", Content: "retained words"}}))
	meta, _ := chatstore.ReadMetadata(chat.Workspace)
	meta.ArchivedAt, meta.Pinned = time.Now(), true
	if err := chatstore.WriteMetadata(chat.Workspace, meta); err != nil {
		t.Fatal(err)
	}
	if err := writers.Close(); err != nil {
		t.Fatal(err)
	}

	nextWriters, err := events.NewWriters(logs)
	if err != nil {
		t.Fatal(err)
	}
	defer nextWriters.Close()
	nextBus := events.NewBus()
	nextRegistry := session.NewRegistry(nextBus, nextWriters, func(id string) (*config.Connection, bool) { return connection, id == connection.ID }, 40, func() config.Config { return cfg })
	nextRegistry.SetProfileRoot(root)
	restored, _, err := restoreRetainedChats(nextWriters, nextRegistry, nextBus, 0)
	if err != nil || len(restored) != 1 || restored[0].Snapshot().Label != "kept name" {
		t.Fatalf("restore=%v err=%v", restored, err)
	}
	meta, err = chatstore.ReadMetadata(chat.Workspace)
	if err != nil || meta.ArchivedAt.IsZero() || !meta.Pinned {
		t.Fatalf("metadata=%+v err=%v", meta, err)
	}
}

func TestRetainedChatsRestoreWithoutOperationalLogsAndDeleteExplicitly(t *testing.T) {
	root, workspace := t.TempDir(), t.TempDir()
	logs := filepath.Join(root, "logs")
	cfg := config.Defaults(workspace)
	connection := &cfg.Connections[0]
	connections := func(id string) (*config.Connection, bool) { return connection, id == connection.ID }

	firstWriters, err := events.NewWriters(logs)
	if err != nil {
		t.Fatal(err)
	}
	firstBus := events.NewBus()
	firstBus.SetDurableSink(firstWriters.WriteRecord, nil, nil)
	firstRegistry := session.NewRegistry(firstBus, firstWriters, connections, 40, func() config.Config { return cfg })
	firstRegistry.SetProfileRoot(root)
	item, err := firstRegistry.Create("main", cfg.DefaultAgentID(), workspace)
	if err != nil {
		t.Fatal(err)
	}
	message := events.Message{ID: "m1", Role: "user", Category: "history", Content: "retained words"}
	item.Append(message)
	firstBus.Publish(events.New(events.MessageAppended, item.ID, "", map[string]any{"message": message}))
	if err := firstRegistry.RenameBy(item.ID, "durable name", "c"); err != nil {
		t.Fatal(err)
	}
	other, err := firstRegistry.CreateLike(item.ID)
	if err != nil {
		t.Fatal(err)
	}
	launchEvents, unsubscribe := firstBus.Subscribe()
	defer unsubscribe()
	publishServiceSetupInvitation(firstRegistry, firstBus)
	invitation := <-launchEvents
	data, _ := invitation.Data.(map[string]any)
	if invitation.Type != events.ServiceIdentityUnavailable || invitation.SessionID != other.ID || data["action"] != "provision" || data["launch"] != true {
		t.Fatalf("launch invitation=%+v", invitation)
	}
	otherMessage := events.Message{ID: "m2", Role: "user", Category: "history", Content: "independent context"}
	other.Append(otherMessage)
	firstBus.Publish(events.New(events.MessageAppended, other.ID, "", map[string]any{"message": otherMessage}))
	if err := firstWriters.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(logs); err != nil {
		t.Fatal(err)
	}

	secondWriters, err := events.NewWriters(logs)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = secondWriters.Close() })
	secondBus := events.NewBus()
	secondBus.SetDurableSink(secondWriters.WriteRecord, nil, nil)
	secondRegistry := session.NewRegistry(secondBus, secondWriters, connections, 40, func() config.Config { return cfg })
	restored, _, err := restoreRetainedChats(secondWriters, secondRegistry, secondBus, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(restored) != 2 {
		t.Fatalf("restored chats=%d", len(restored))
	}
	byID := map[string]session.Snapshot{}
	for _, restoredChat := range restored {
		byID[restoredChat.ID] = restoredChat.Snapshot()
	}
	if snapshot := byID[item.ID]; snapshot.Label != "durable name" || len(snapshot.Messages) != 1 || snapshot.Messages[0].Content != "retained words" {
		t.Fatalf("restored first snapshot=%+v", snapshot)
	}
	if snapshot := byID[other.ID]; len(snapshot.Messages) != 1 || snapshot.Messages[0].Content != "independent context" {
		t.Fatalf("restored second snapshot=%+v", snapshot)
	}
	for _, restoredChat := range restored {
		if err := secondRegistry.Close(restoredChat.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := secondRegistry.Delete(restoredChat.ID); err != nil {
			t.Fatal(err)
		}
	}
	paths, err := secondWriters.DurableChatPaths()
	if err != nil || len(paths) != 0 {
		t.Fatalf("durable paths after explicit delete=%v err=%v", paths, err)
	}
}

func TestDuplicateAndOrphanedHelperDoNotBlockStartup2sc(t *testing.T) {
	root := t.TempDir()
	cfg := config.Defaults(filepath.Join(root, "workspace"))
	cfg.Agents = []config.Agent{{Name: "Primary", B: cfg.Connections[0].ID}, {Name: "Helper", B: cfg.Connections[0].ID}}
	connection := &cfg.Connections[0]
	resolve := func(id string) (*config.Connection, bool) { return connection, id == connection.ID }
	firstWriters, err := events.NewWriters(filepath.Join(root, "logs"))
	if err != nil {
		t.Fatal(err)
	}
	firstBus := events.NewBus()
	firstBus.SetDurableSink(firstWriters.WriteRecord, nil, nil)
	firstRegistry := session.NewRegistry(firstBus, firstWriters, resolve, 40, func() config.Config { return cfg })
	firstRegistry.SetProfileRoot(root)
	primary, err := firstRegistry.Create("primary stand-in", config.AgentID("Primary"), "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = firstRegistry.Create("helper stand-in", config.AgentID("Helper"), ""); err != nil {
		t.Fatal(err)
	}
	if _, err = chatstore.New(filepath.Join(root, "chats")).Create(primary.ID, "duplicate stand-in", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err = firstWriters.Close(); err != nil {
		t.Fatal(err)
	}
	cfg.Agents = cfg.Agents[:1]
	secondWriters, err := events.NewWriters(filepath.Join(root, "logs"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = secondWriters.Close() })
	secondBus := events.NewBus()
	secondBus.SetDurableSink(secondWriters.WriteRecord, nil, nil)
	secondRegistry := session.NewRegistry(secondBus, secondWriters, resolve, 40, func() config.Config { return cfg })
	secondRegistry.SetProfileRoot(root)
	oldWriter := log.Writer()
	defer log.SetOutput(oldWriter)
	var output bytes.Buffer
	log.SetOutput(&output)
	restored, _, err := restoreRetainedChats(secondWriters, secondRegistry, secondBus, 0)
	if err != nil || len(restored) != 1 || restored[0].ID != primary.ID {
		t.Fatalf("restored=%v err=%v", restored, err)
	}
	if !strings.Contains(output.String(), "removed 1 leftover folder") || !strings.Contains(output.String(), "unknown agent") || strings.Contains(output.String(), "duplicate chat id") {
		t.Fatalf("restore log did not name both dispositions: %s", output.String())
	}
}

func TestServiceIdentityStartupNoticeNamesConfiguredState(t *testing.T) {
	service := config.ShellServiceAccount{Enabled: true, Account: "agentb-svc"}
	if got := serviceIdentityStartupNotice(service, credential.Status{}); got != "service identity not set up: enabled=true; account=agentb-svc; credential=missing" {
		t.Fatalf("missing credential notice=%q", got)
	}
	if got := serviceIdentityStartupNotice(service, credential.Status{Stored: true}); got != "service identity not set up: enabled=true; account=agentb-svc; credential=stored" {
		t.Fatalf("stored credential notice=%q", got)
	}
}

func TestRestoreRetainedChatsBootstrapsNewestLegacyOperationalGeneration(t *testing.T) {
	root, workspace := t.TempDir(), t.TempDir()
	logs := filepath.Join(root, "logs")
	cfg := config.Defaults(workspace)
	connection := &cfg.Connections[0]
	connections := func(id string) (*config.Connection, bool) { return connection, id == connection.ID }
	firstWriters, err := events.NewWriters(logs)
	if err != nil {
		t.Fatal(err)
	}
	firstBus := events.NewBus()
	firstBus.SetDurableSink(firstWriters.WriteRecord, nil, nil)
	firstRegistry := session.NewRegistry(firstBus, firstWriters, connections, 40, func() config.Config { return cfg })
	item, err := firstRegistry.Create("upgrade chat", cfg.DefaultAgentID(), workspace)
	if err != nil {
		t.Fatal(err)
	}
	message := events.Message{ID: "legacy", Role: "user", Category: "history", Content: "before upgrade"}
	item.Append(message)
	firstBus.Publish(events.New(events.MessageAppended, item.ID, "", map[string]any{"message": message}))
	if err := firstWriters.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(root, "chats")); err != nil {
		t.Fatal(err)
	}

	secondWriters, err := events.NewWriters(logs)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = secondWriters.Close() })
	secondBus := events.NewBus()
	secondBus.SetDurableSink(secondWriters.WriteRecord, nil, nil)
	secondRegistry := session.NewRegistry(secondBus, secondWriters, connections, 40, func() config.Config { return cfg })
	restored, _, err := restoreRetainedChats(secondWriters, secondRegistry, secondBus, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(restored) != 1 || restored[0].Snapshot().Messages[0].Content != "before upgrade" {
		t.Fatalf("legacy restore=%+v", restored)
	}
	paths, err := secondWriters.DurableChatPaths()
	if err != nil || len(paths) != 1 {
		t.Fatalf("seeded durable paths=%v err=%v", paths, err)
	}
}

func TestReadServingFactsCompleteness(t *testing.T) {
	path := filepath.Join(t.TempDir(), "SERVING.md")
	if facts := readServingFacts(path); facts.Complete {
		t.Fatal("missing file reported complete")
	}
	if err := os.WriteFile(path, []byte("tokenize_idle_ms=8\ntokenize_blocks_on_slot=no\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if facts := readServingFacts(path); facts.Complete {
		t.Fatal("partial file reported complete")
	}
	if err := os.WriteFile(path, []byte("tokenize_idle_ms=8\ntokenize_busy_ms=9\ntokenize_blocks_on_slot=no\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	facts := readServingFacts(path)
	if !facts.Complete || facts.TokenizeIdleMS != 8 || facts.TokenizeBusyMS != 9 || facts.TokenizeBlocksOnSlot != "no" {
		t.Fatalf("unexpected facts: %+v", facts)
	}
}

func TestStartupElevationGuard(t *testing.T) {
	if err := startupElevationError(false); err != nil {
		t.Fatalf("standard token refused: %v", err)
	}
	err := startupElevationError(true)
	if err == nil || !strings.Contains(err.Error(), "refuses to run") || !strings.Contains(err.Error(), "File Explorer") {
		t.Fatalf("elevated token error = %v", err)
	}
}

func TestAllUsersInstallIsTheOnlyElevatedApplicationMode(t *testing.T) {
	for _, test := range []struct {
		executable string
		arguments  []string
		want       bool
	}{
		{`C:\download\Agent_b-setup.exe`, []string{"--all-users"}, true},
		{`C:\app\Agent_b.exe`, []string{"--install", "--all-users"}, true},
		{`C:\app\Agent_b.exe`, []string{"--all-users"}, false},
		{`C:\app\Agent_b.exe`, []string{"--install"}, false},
	} {
		if got := allUsersInstallRequested(test.executable, test.arguments); got != test.want {
			t.Fatalf("allUsersInstallRequested(%q, %v)=%t, want %t", test.executable, test.arguments, got, test.want)
		}
	}
}

func TestResolveStartupPathsPrecedence(t *testing.T) {
	cwd := t.TempDir()
	t.Chdir(cwd)
	localBase := t.TempDir()
	t.Setenv("LOCALAPPDATA", localBase)
	installedConfig := filepath.Join(localBase, "Agent_b", "harness.json")
	if err := os.MkdirAll(filepath.Dir(installedConfig), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(installedConfig, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	environmentConfig := filepath.Join(t.TempDir(), "environment.json")
	explicitConfig := filepath.Join(t.TempDir(), "explicit.json")
	t.Setenv("AGENTB_CONFIG", environmentConfig)

	paths, err := resolveStartupPaths(explicitConfig, filepath.Join(cwd, "application"), filepath.Join(cwd, "data"))
	if err != nil {
		t.Fatal(err)
	}
	if paths.Config != explicitConfig || paths.Data != filepath.Join(cwd, "data") || paths.Application != filepath.Join(cwd, "application") {
		t.Fatalf("explicit paths = %+v", paths)
	}

	paths, err = resolveStartupPaths("", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if paths.Config != environmentConfig || paths.Data != filepath.Join(localBase, "Agent_b") {
		t.Fatalf("environment paths = %+v", paths)
	}

	t.Setenv("AGENTB_CONFIG", "")
	paths, err = resolveStartupPaths("", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if paths.Config != installedConfig || paths.Data != filepath.Join(localBase, "Agent_b") {
		t.Fatalf("installed paths = %+v", paths)
	}

	if err := os.Remove(installedConfig); err != nil {
		t.Fatal(err)
	}
	paths, err = resolveStartupPaths("", "", "")
	if err != nil {
		t.Fatal(err)
	}
	// Item 2gw (v1.2.5): the CONFIG and the DATA root still fall back to the
	// working directory in development - those are the operator's files. The
	// APPLICATION root does not: the binary's own web, prompts and scripts live
	// beside the binary, wherever it is run from.
	executable, execErr := os.Executable()
	if execErr != nil {
		t.Fatal(execErr)
	}
	wantApplication := filepath.Dir(executable)
	if resolved, linkErr := filepath.EvalSymlinks(executable); linkErr == nil {
		wantApplication = filepath.Dir(resolved)
	}
	if paths.Config != filepath.Join(cwd, "harness.json") || paths.Data != cwd || paths.Application != wantApplication {
		t.Fatalf("development paths = %+v", paths)
	}
}

func TestTenStartsKeepThreeMegabyteChatJournal36t(t *testing.T) {
	root := t.TempDir()
	runs, writers, _ := scheduledFixtureOnDisk(t, "http://127.0.0.1", root, false)
	item, err := runs.registry.Create("Fixture", "", root)
	if err != nil {
		t.Fatal(err)
	}
	message := events.Message{ID: "m-1", Role: "user", Content: strings.Repeat("x", 3<<20)}
	item.Append(message)
	runs.bus.Publish(events.New(events.MessageAppended, item.ID, "", map[string]any{"message": message}))
	path := filepath.Join(writers.ChatDir(), item.ID+".jsonl")
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := writers.Close(); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 10; i++ {
		next, w, projector := scheduledFixtureOnDisk(t, "http://127.0.0.1", root, false)
		if _, _, err := restoreRetainedChats(w, next.registry, next.bus, 0, projector); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if after.Size() > before.Size()+10*1024 {
		t.Fatalf("retained journal grew from %d to %d", before.Size(), after.Size())
	}
}
