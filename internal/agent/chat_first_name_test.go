package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"harness/internal/events"
	"harness/internal/llm"
	"harness/internal/session"
)

// Item 2go (v1.2.5): the name comes from the operator's first message, once.
// These are the cases the rule is written in terms of: the first clause or the
// first six words, whichever is shorter, trimmed of punctuation.
func TestFirstMessageNameTakesTheShorterOfClauseAndSixWords(t *testing.T) {
	for _, item := range []struct{ message, want string }{
		{"fix the login bug in acme", "fix the login bug in acme"},
		{"fix the login bug in acme and then deploy it", "fix the login bug in acme"},
		{"Fix the login bug. Then deploy.", "Fix the login bug"},
		{"read AGENTS.md, then tell me what it says", "read AGENTS.md"},
		{"why is the gate red?", "why is the gate red"},
		{"deploy", "deploy"},
		{"  padded   spacing   here  ", "padded spacing here"},
		{"first line\nsecond line", "first line"},
		{"a, b", "a"},
		{"!!!", ""},
		{"", ""},
		// A dotted version or a file name is not the end of a thought.
		{"bump to v1.2.5 everywhere", "bump to v1.2.5 everywhere"},
		{"edit user.go so it compiles", "edit user.go so it compiles"},
	} {
		if got := firstMessageName(item.message); got != item.want {
			t.Fatalf("firstMessageName(%q) = %q, want %q", item.message, got, item.want)
		}
	}
}

func TestFirstMessageNameIsBounded(t *testing.T) {
	long := ""
	for i := 0; i < 40; i++ {
		long += "abcdefghij "
	}
	name := firstMessageName(long)
	if len([]rune(name)) > 80 {
		t.Fatalf("name is %d runes: %q", len([]rune(name)), name)
	}
	if words := len([]rune(name)); words == 0 {
		t.Fatal("a long message still has a name")
	}
}

func TestFirstMessageNameStaysAfterReplies32t(t *testing.T) {
	item := &session.Session{ID: "fixture"}
	runner := &Runner{renameSession: func(_, label, _ string) error { item.Label = label; return nil }}
	runner.nameFromFirstMessage(item, "Check the first fixture.")
	runner.nameFromFirstMessage(item, "Open another file.")
	if item.Label != "Check the first fixture" {
		t.Fatalf("chat label = %q", item.Label)
	}
}

func TestFirstCompletedReplyNamesItsChatOnce336(t *testing.T) {
	for _, mode := range []string{"success", "failure", "empty", "timeout", "manual"} {
		t.Run(mode, func(t *testing.T) {
			var calls, nameCalls atomic.Int32
			entered, release := make(chan struct{}), make(chan struct{})
			titleEntered, titleRelease := make(chan struct{}), make(chan struct{})
			model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Stream    bool
					Messages  []llm.Message
					MaxTokens int `json:"max_tokens"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					http.Error(w, "bad request", 400)
					return
				}
				if body.Stream {
					if calls.Add(1) == 1 && mode == "manual" {
						close(entered)
						<-release
					}
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Fixture first answer.\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
					return
				}
				attempt := nameCalls.Add(1)
				if attempt == 1 && mode == "success" {
					close(titleEntered)
					select {
					case <-titleRelease:
					case <-r.Context().Done():
						return
					}
				}
				wantMessage := "Check the synthetic fixture."
				if attempt > 1 {
					wantMessage = "Open the next fixture."
				}
				if body.MaxTokens != chatNameTokens || len(body.Messages) != 2 ||
					body.Messages[0].Content != "Name this chat in five words or fewer. Return plain text only." ||
					body.Messages[1].Content != "Message:\n"+wantMessage+"\n\nReply:\nFixture first answer." {
					t.Errorf("unexpected naming request: %+v", body)
				}
				if attempt > 1 {
					fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"Synthetic Follow-up Results"},"finish_reason":"stop"}]}`)
					return
				}
				switch mode {
				case "failure":
					http.Error(w, "synthetic failure", 503)
				case "timeout":
					<-r.Context().Done()
				default:
					title := ""
					if mode == "success" {
						title = "Synthetic Check Results"
					}
					fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","content":%q},"finish_reason":"stop"}]}`, title)
				}
			}))
			defer model.Close()
			_, _, item, scheduler := schedulerFixture(t, model.URL)
			item.Label = ""
			scheduler.runner.SetSessionRenamer(scheduler.registry.RenameBy)
			stream, unsubscribe := scheduler.bus.Subscribe()
			defer unsubscribe()
			if _, err := scheduler.Submit(t.Context(), item.ID, "Check the synthetic fixture."); err != nil {
				t.Fatal(err)
			}
			if mode == "manual" {
				select {
				case <-entered:
					err := scheduler.registry.Rename(item.ID, "My title")
					close(release)
					if err != nil {
						t.Fatal(err)
					}
				case <-time.After(3 * time.Second):
					t.Fatal("first request did not start")
				}
			}
			waitEvent := func(kind string) {
				t.Helper()
				ctx, cancel := context.WithTimeout(t.Context(), 13*time.Second)
				defer cancel()
				for {
					select {
					case event := <-stream:
						if event.Type == kind {
							return
						}
					case <-ctx.Done():
						t.Fatalf("missing %s, label=%q, naming requests=%d", kind, item.Snapshot().Label, nameCalls.Load())
					}
				}
			}
			waitEvent(events.RunStopped)
			want := "Check the synthetic fixture"
			wantCalls := int32(1)
			if mode == "success" {
				select {
				case <-titleEntered:
				case <-time.After(3 * time.Second):
					t.Fatal("title request did not start")
				}
				next, err := scheduler.Submit(t.Context(), item.ID, "Open the next fixture.")
				close(titleRelease)
				if err != nil || !next.Queued {
					t.Fatalf("next message did not wait for the connection slot: %+v, %v", next, err)
				}
			}
			if mode == "manual" {
				want, wantCalls = "My title", 0
			} else {
				waitEvent(events.ChatNamed)
			}
			if mode == "success" {
				want = "Synthetic Check Results"
			}
			if mode != "success" {
				if _, err := scheduler.Submit(t.Context(), item.ID, "Open the next fixture."); err != nil {
					t.Fatal(err)
				}
			}
			waitEvent(events.RunStopped)
			if mode == "failure" || mode == "empty" || mode == "timeout" {
				waitEvent(events.ChatNamed)
				want, wantCalls = "Synthetic Follow-up Results", 2
			}
			if got := item.Snapshot().Label; got != want || nameCalls.Load() != wantCalls {
				t.Fatalf("label=%q want=%q naming requests=%d want=%d", got, want, nameCalls.Load(), wantCalls)
			}
		})
	}
}

// item 3cc: a thinking model that needs more than 96 tokens still names the chat, and a chat whose
// naming failed before is named at the next start; a name he typed is not touched.
func TestRetainedChatsAreNamedOnceWithRoomToThink3cc(t *testing.T) {
	var calls atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			MaxTokens int `json:"max_tokens"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		calls.Add(1)
		if body.MaxTokens < 200 {
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"","reasoning_content":"a long thought"},"finish_reason":"length"}]}`)
			return
		}
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"Garden notes sorted","reasoning_content":"a long thought"},"finish_reason":"stop"}]}`)
	}))
	defer model.Close()
	_, _, item, scheduler := schedulerFixture(t, model.URL)
	scheduler.runner.SetSessionRenamer(scheduler.registry.RenameBy)
	item.Label = "go"
	item.Messages = []events.Message{{Role: llm.RoleUser, Content: "go"}, {Role: llm.RoleAssistant, Content: "Sorted."}}
	scheduler.NameRetained(t.Context())
	if item.Snapshot().Label != "go" || calls.Load() != 0 {
		t.Fatal("a chat whose naming never failed was asked about")
	}
	item.SetTitleRetry(true)
	scheduler.NameRetained(t.Context())
	scheduler.NameRetained(t.Context())
	if got := item.Snapshot().Label; got != "Garden notes sorted" || calls.Load() != 1 {
		t.Fatalf("label=%q requests=%d", got, calls.Load())
	}
	item.SetTitleRetry(true)
	if err := scheduler.registry.Rename(item.ID, "My title"); err != nil {
		t.Fatal(err)
	}
	scheduler.NameRetained(t.Context())
	if got := item.Snapshot().Label; got != "My title" || calls.Load() != 1 {
		t.Fatalf("a typed name was replaced: %q after %d requests", got, calls.Load())
	}
}
