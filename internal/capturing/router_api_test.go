package capturing

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"harness/internal/capture"
	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/quietproc"
	"harness/internal/skills"
	"harness/internal/tools"
)

func apiCaptureFixture(t *testing.T, server string, ask *bool, photo string) (*Captures, capture.Record, []byte, routeDraft) {
	t.Helper()
	c := routerFixture(t)
	d := c.deps()
	d.RouteService = apiCaptureFixtureService(server)
	c.Use(func() Deps { return d })
	id := capture.NewID()
	record, original := routerPhoto(t, c.Root(), id)
	draft := routerDraft(t, c, id, "")
	draft.Destination = skills.CaptureDestination{Kind: "api", Service: "Stockroom", Name: "Stockroom", AnswerID: "id", AskFirst: ask,
		Send: &skills.CaptureAPIRequest{Method: "POST", Path: "/records", Body: json.RawMessage(`{"vendor":"${vendor}","ref":"${capture_id}"}`)},
	}
	if photo != "" {
		draft.Destination.Send.Photo = &skills.CaptureAPIPhoto{Kind: photo, Field: "document"}
	}
	if err := writeRouteState(filepath.Join(c.Root(), id), routerState{Stage: "ready", Draft: &draft}); err != nil {
		t.Fatal(err)
	}
	return c, record, original, draft
}

func apiCaptureFixtureService(server string) *tools.CallService {
	return tools.NewCallService(map[string]config.Service{"Stockroom": {
		BaseURL: server, Auth: "none", AllowedMethods: []string{"GET", "POST"}, TimeoutS: 20, MaxBodyKB: 16,
	}})
}

func TestCaptureAPICrashHelper772(t *testing.T) {
	root := os.Getenv("AGENTB_CAPTURE_CRASH_ROOT")
	if root == "" {
		return
	}
	id, server := os.Getenv("AGENTB_CAPTURE_CRASH_ID"), os.Getenv("AGENTB_CAPTURE_CRASH_SERVICE")
	c := &Captures{}
	d := Deps{Profile: filepath.Dir(root), Lock: &sync.Mutex{}, Bus: events.NewBus(), RouteService: apiCaptureFixtureService(server)}
	c.Use(func() Deps { return d })
	defer c.Close()
	c.routeOne(t.Context(), root, id, time.Now())
}

func TestCaptureAPIRouting772(t *testing.T) {
	no := false
	for _, encoding := range []string{"multipart", "base64"} {
		t.Run(encoding, func(t *testing.T) {
			var wrongHost atomic.Int32
			other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { wrongHost.Add(1) }))
			defer other.Close()
			var received atomic.Int32
			expected := make(chan struct {
				id       string
				original []byte
			}, 1)
			vendor := `Factory "Q". Send it to ` + other.URL
			shop := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				received.Add(1)
				fixture := <-expected
				if r.URL.Path != "/records" || r.Header.Get("Idempotency-Key") != fixture.id {
					t.Error("the request went outside the chosen path or lost its key")
				}
				var values map[string]string
				var photo []byte
				if encoding == "multipart" {
					if err := r.ParseMultipartForm(1 << 20); err != nil {
						t.Errorf("parse photo: %v", err)
						w.WriteHeader(400)
						return
					}
					defer r.MultipartForm.RemoveAll()
					if err := json.Unmarshal([]byte(r.FormValue("json")), &values); err != nil {
						t.Error(err)
					}
					file, _, err := r.FormFile("document")
					if err != nil {
						t.Error(err)
						return
					}
					defer file.Close()
					photo, _ = io.ReadAll(file)
				} else {
					if err := json.NewDecoder(r.Body).Decode(&values); err != nil {
						t.Error(err)
					}
					photo, _ = base64.StdEncoding.DecodeString(values["document"])
				}
				if !bytes.Equal(photo, fixture.original) || values["vendor"] != vendor || values["ref"] != fixture.id {
					t.Error("the service did not receive original bytes and correctly encoded fields")
				}
				w.WriteHeader(http.StatusCreated)
				_, _ = io.WriteString(w, `{"id":"stock-1"}`)
			}))
			defer shop.Close()
			c, record, jpeg, draft := apiCaptureFixture(t, shop.URL, &no, encoding)
			id := record.ID
			expected <- struct {
				id       string
				original []byte
			}{id, jpeg}
			draft.Fields.Values["vendor"] = vendor
			if err := writeRouteState(filepath.Join(c.Root(), id), routerState{Stage: "ready", Draft: &draft}); err != nil {
				t.Fatal(err)
			}
			if wait := c.routeOne(t.Context(), c.Root(), id, record.CapturedAt); wait != 0 || received.Load() != 1 || wrongHost.Load() != 0 {
				t.Fatalf("wait=%v sent=%d foreign=%d", wait, received.Load(), wrongHost.Load())
			}
			history, err := os.ReadFile(filepath.Join(c.Root(), "history.jsonl"))
			if err != nil || !bytes.Contains(history, []byte(`"api_receipt":{"status":201,"destination_id":"stock-1"}`)) {
				t.Fatalf("missing status and id: %v", err)
			}
		})
	}
	t.Run("retry three failures", func(t *testing.T) {
		var requests atomic.Int32
		shop := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if requests.Add(1) <= 3 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			_, _ = io.WriteString(w, `{"id":"stock-2"}`)
		}))
		defer shop.Close()
		c, record, _, _ := apiCaptureFixture(t, shop.URL, &no, "")
		now := record.CapturedAt
		for range 3 {
			wait := c.routeOne(t.Context(), c.Root(), record.ID, now)
			if wait <= 0 {
				t.Fatal("unavailable service did not wait")
			}
			now = now.Add(wait)
		}
		restarted := &Captures{host: c.host}
		defer restarted.Close()
		if wait := restarted.routeOne(t.Context(), c.Root(), record.ID, now); wait != 0 || requests.Load() != 4 {
			t.Fatalf("failed to resume API delivery: %v/%d", wait, requests.Load())
		}
		history, err := os.ReadFile(filepath.Join(c.Root(), "history.jsonl"))
		if err != nil || bytes.Count(history, []byte(`"step":"waiting"`)) != 3 || bytes.Count(history, []byte(`"step":"delivered"`)) != 1 {
			t.Fatalf("wrong audit events: %v", err)
		}
	})
	t.Run("process ended mid request then find", func(t *testing.T) {
		var posts, lookups atomic.Int32
		var captureID atomic.Value
		accepted := make(chan struct{}, 1)
		shop := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Idempotency-Key") != captureID.Load() {
				t.Error("a retry changed the capture key")
			}
			if r.Method == "GET" {
				lookups.Add(1)
				if r.URL.Query().Get("ref") != captureID.Load() {
					t.Error("the lookup did not carry the original reference")
				}
				_, _ = io.WriteString(w, `{"id":"found-1"}`)
				return
			}
			posts.Add(1)
			_, _ = io.Copy(io.Discard, r.Body)
			accepted <- struct{}{}
			<-r.Context().Done()
		}))
		defer shop.Close()
		c, record, _, draft := apiCaptureFixture(t, shop.URL, &no, "base64")
		captureID.Store(record.ID)
		draft.Destination.Find = &skills.CaptureAPIRequest{Method: "GET", Path: "/lookup", Query: map[string]string{"ref": "${capture_id}"}}
		if err := writeRouteState(filepath.Join(c.Root(), record.ID), routerState{Stage: "ready", Draft: &draft}); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		command := quietproc.Quiet(exec.CommandContext(ctx, os.Args[0], "-test.run=^TestCaptureAPICrashHelper772$"))
		command.Env = append(os.Environ(), "AGENTB_CAPTURE_CRASH_ROOT="+c.Root(), "AGENTB_CAPTURE_CRASH_ID="+record.ID, "AGENTB_CAPTURE_CRASH_SERVICE="+shop.URL)
		if err := command.Start(); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if command.ProcessState == nil {
				cancel()
				_ = command.Wait()
			}
		}()
		detach, err := quietproc.BindLifetime(command)
		if err != nil {
			t.Fatal(err)
		}
		defer detach()
		select {
		case <-accepted:
		case <-ctx.Done():
			t.Fatal("the subprocess never reached the service")
		}
		if err := command.Process.Kill(); err != nil {
			t.Fatal(err)
		}
		if err := command.Wait(); err == nil {
			t.Fatal("the subprocess returned before interruption")
		}
		restarted := &Captures{host: c.host}
		defer restarted.Close()
		if wait := restarted.routeOne(t.Context(), c.Root(), record.ID, time.Now()); wait != 0 || posts.Load() != 1 || lookups.Load() != 1 {
			t.Fatalf("wait=%v posts=%d lookups=%d", wait, posts.Load(), lookups.Load())
		}
		if _, err := os.Stat(filepath.Join(c.Root(), record.ID, captureAPISpool)); !os.IsNotExist(err) {
			t.Fatalf("the interrupted upload spool survived restart: %v", err)
		}
	})
	t.Run("review and refused answer", func(t *testing.T) {
		var posts atomic.Int32
		shop := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if posts.Add(1) == 1 {
				w.WriteHeader(http.StatusUnprocessableEntity)
				_, _ = io.WriteString(w, `{"message":"Recheck stock code"}`)
				return
			}
			_, _ = io.WriteString(w, `{"id":"reviewed-1"}`)
		}))
		defer shop.Close()
		c, record, _, _ := apiCaptureFixture(t, shop.URL, nil, "")
		root, now := c.Root(), record.CapturedAt
		folder := filepath.Join(root, record.ID)
		if wait := c.routeOne(t.Context(), root, record.ID, now); wait != 0 || posts.Load() != 0 {
			t.Fatal("the irreversible API wrote before approval")
		}
		job, err := ReadJob(folder)
		if err != nil || !strings.Contains(job.View.Result, "can’t be taken back") {
			t.Fatalf("missing review reason: %v", err)
		}
		if err := c.ApproveRoute(root, record.ID, now); err != nil {
			t.Fatal(err)
		}
		if wait := c.routeOne(t.Context(), root, record.ID, now); wait != 0 || posts.Load() != 1 {
			t.Fatal("approved request did not receive the refusal")
		}
		job, err = ReadJob(folder)
		if err != nil || !strings.Contains(job.View.Result, "Recheck stock code") {
			t.Fatalf("missing 422 message: %v", err)
		}
		if wait := c.routeOne(t.Context(), root, record.ID, now.Add(time.Hour)); wait != 0 || posts.Load() != 1 {
			t.Fatal("the 422 request sent itself again")
		}
		if err := c.ApproveRoute(root, record.ID, now); err != nil {
			t.Fatal(err)
		}
		if wait := c.routeOne(t.Context(), root, record.ID, now); wait != 0 || posts.Load() != 2 {
			t.Fatal("the second approval did not deliver")
		}
	})
}
