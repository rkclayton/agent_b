package agent

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/llm"
	"harness/internal/session"
	"harness/internal/tools"
)

type titleFixtureRequest struct {
	Stream   bool          `json:"stream"`
	Messages []llm.Message `json:"messages"`
}

func TestTheNextAnswerNamesAChatAfterItsFirstRunWasInterrupted3dn(t *testing.T) {
	for _, reason := range []string{"aborted_mid_model", "model_error", "app_ended"} {
		t.Run(reason, func(t *testing.T) {
			model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var request titleFixtureRequest
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Error(err)
					return
				}
				if request.Stream {
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"The fixture is ready.\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
					return
				}
				fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"Fixture ready"},"finish_reason":"stop"}]}`)
			}))
			defer model.Close()
			_, _, item, scheduler := schedulerFixture(t, model.URL)
			item.Label = ""
			scheduler.runner.SetSessionRenamer(scheduler.registry.RenameBy)
			scheduler.runner.AppendUser(item, events.Message{ID: "original", Role: llm.RoleUser, Content: "Check the fixture directory."})
			if reason != "model_error" {
				item.RecordModelTurn()
			}
			item.SetRun(session.RunState{Status: "idle", LastRunID: "first", LastStopReason: reason})
			stream, unsubscribe := scheduler.bus.Subscribe()
			defer unsubscribe()
			if _, err := scheduler.Submit(t.Context(), item.ID, "Try the check again."); err != nil {
				t.Fatal(err)
			}
			waitForChatName3dn(t, stream, item, "Fixture ready")
		})
	}
}

func TestTheFirstReplyNamesAChatWhileTheModelIsStillStreaming3dn(t *testing.T) {
	resume := make(chan struct{})
	namePrompt := make(chan string, 1)
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request titleFixtureRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			return
		}
		if request.Stream {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"The garden notes are sorted.\"}}]}\n\n")
			w.(http.Flusher).Flush()
			select {
			case <-resume:
			case <-r.Context().Done():
				return
			}
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
			return
		}
		if len(request.Messages) == 2 {
			if text, ok := request.Messages[1].Content.(string); ok {
				namePrompt <- text
			}
		}
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"Sorted garden notes"},"finish_reason":"stop"}]}`)
	}))
	defer model.Close()
	defer close(resume)
	_, connection, item, scheduler := schedulerFixture(t, model.URL)
	connection.MaxConcurrent = 2
	cfg := scheduler.cfg()
	cfg.Connections[0].MaxConcurrent = 2
	scheduler.cfg = func() config.Config { return cfg }
	item.Label = ""
	scheduler.runner.SetSessionRenamer(scheduler.registry.RenameBy)
	stream, unsubscribe := scheduler.bus.Subscribe()
	defer unsubscribe()
	if _, err := scheduler.Submit(t.Context(), item.ID, "go"); err != nil {
		t.Fatal(err)
	}
	waitForChatName3dn(t, stream, item, "Sorted garden notes")
	if !scheduler.Active(item.ID) {
		t.Fatal("the chat was named only after the run ended")
	}
	select {
	case prompt := <-namePrompt:
		workspace, _ := item.WorkspaceLocation()
		if !strings.Contains(prompt, "Folder:\n"+filepath.Base(workspace)) || !strings.Contains(prompt, "Reply:\nThe garden notes are sorted.") || strings.Contains(prompt, "Message:\ngo") {
			t.Fatal("the title prompt must use the reply and folder for a one-word input")
		}
	default:
		t.Fatal("title request was not sent")
	}
}

func TestAOneSlotConnectionNamesTheChatBetweenModelRequests3dn(t *testing.T) {
	var streams atomic.Int32
	resume := make(chan struct{})
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request titleFixtureRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			return
		}
		if !request.Stream {
			if streams.Load() != 1 {
				t.Error("title request did not use the gap before the second model request")
			}
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"Fixture file review"},"finish_reason":"stop"}]}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if streams.Add(1) == 1 {
			fmt.Fprintln(w, `data: {"choices":[{"delta":{"content":"I will check the file."},"finish_reason":null}]}`)
			fmt.Fprintln(w)
			fmt.Fprintln(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"fixture.txt\"}"}}]},"finish_reason":"tool_calls"}]}`)
			fmt.Fprint(w, "\ndata: [DONE]\n\n")
			return
		}
		select {
		case <-resume:
		case <-r.Context().Done():
			return
		}
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"The check is done.\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer model.Close()
	defer close(resume)
	_, _, item, scheduler := schedulerFixture(t, model.URL)
	item.Label = ""
	scheduler.runner.tools = tools.New(delegateFixtureTool{"read_file"})
	scheduler.runner.SetSessionRenamer(scheduler.registry.RenameBy)
	stream, unsubscribe := scheduler.bus.Subscribe()
	defer unsubscribe()
	if _, err := scheduler.Submit(t.Context(), item.ID, "Check the fixture file."); err != nil {
		t.Fatal(err)
	}
	waitForChatName3dn(t, stream, item, "Fixture file review")
	if !scheduler.Active(item.ID) {
		t.Fatal("the run ended before the chat was named")
	}
}

func waitForChatName3dn(t *testing.T, stream <-chan events.Event, item *session.Session, want string) {
	t.Helper()
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	for {
		select {
		case event := <-stream:
			if event.Type == events.ChatNamed {
				if got, _ := item.AutomaticName(); got != want {
					t.Fatalf("chat title is %q, want %q", got, want)
				}
				return
			}
		case <-timer.C:
			got, _ := item.AutomaticName()
			t.Fatalf("no title request saved, current title %q", got)
		}
	}
}
