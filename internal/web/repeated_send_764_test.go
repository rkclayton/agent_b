package web

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRepeatedPageAndPhoneMessages764(t *testing.T) {
	release := make(chan struct{})
	entered := make(chan struct{})
	var once, started sync.Once
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		started.Do(func() { close(entered) })
		<-release
		writeModelDone(w)
	}))
	defer func() { once.Do(func() { close(release) }); model.Close() }()
	f := newAgentConnectionFixture(t, model.URL, model.URL)
	send := func(key string) {
		body := fmt.Sprintf(`{"session_id":%q,"text":"same"}`, f.session.ID)
		req := httptest.NewRequest(http.MethodPost, "/api/message", strings.NewReader(body))
		req.Header.Set("Idempotency-Key", key)
		response := httptest.NewRecorder()
		f.server.message(response, req)
		if response.Code != 202 {
			t.Error(response.Code, response.Body.String())
		}
	}
	send("start")
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("model did not start")
	}
	send("one")
	send("two")
	var group sync.WaitGroup
	for range 8 {
		group.Go(func() { send("retry") })
	}
	group.Wait()
	for _, id := range []int{1, 2, 2} {
		unit := []byte(fmt.Sprintf(`{"v":1,"kind":"request","id":"%032x","route":"message","body":{"session_id":%q,"text":"same"}}`, id, f.session.ID))
		if response := f.server.DispatchAppMessage("pairing", unit); !strings.Contains(string(response), `"status":202`) {
			t.Error(string(response))
		}
	}
	send("")
	send("")
	users := 0
	for _, m := range f.session.MessagesCopy() {
		if m.Role == "user" && m.Content == "same" {
			users++
		}
	}
	if users != 8 || f.session.Snapshot().QueuedMessages != 7 {
		t.Errorf("got %d user messages, %d queued", users, f.session.Snapshot().QueuedMessages)
	}
	once.Do(func() { close(release) })
	deadline := time.Now().Add(10 * time.Second)
	for f.scheduler.Active(f.session.ID) {
		if time.Now().After(deadline) {
			t.Fatal("still active")
		}
		time.Sleep(time.Millisecond)
	}
}
