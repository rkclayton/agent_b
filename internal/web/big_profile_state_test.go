package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"harness/internal/projection"
)

func TestBigProfileOpeningState(t *testing.T) {
	for _, n := range []int{20, 312, 1000} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			s := measuredServer(t, 0, 0)
			for i := 0; i < n; i++ {
				id := fmt.Sprintf("fixture-%04d", i)
				dir := filepath.Join(s.roots.Workspace, strings.Repeat("project-subfolder/", 4), id)
				row := projection.Snapshot{ID: id, AgentID: "fixture", ConnectionID: "fixture", Label: "Fixture chat " + id, Workspace: dir, WorkspaceDir: dir, MemoryPath: filepath.Join(dir, "memory.md"), CreatedAt: time.UnixMilli(int64(i)).UTC().Format(time.RFC3339Nano)}
				s.projector.SeedChatList(row, func() (projection.Snapshot, error) { return row, nil })
			}
			desktop := caller{ctx: t.Context()}
			for _, c := range []caller{desktop, phoneCaller("fixture", "test")} {
				start := time.Now()
				result := s.stateReply(c, "fixture-0000")
				t.Logf("paired=%v status=%d bytes=%d elapsed=%s", c.paired, result.status, len(result.raw), time.Since(start))
				if result.status != http.StatusOK {
					full := s.snapshotWithSessions(s.desktopFirstScreenSessions(s.projector.CurrentList("-"), "fixture-0000"), false)
					for _, key := range []string{"sessions", "config", "connections", "tools", "folders"} {
						body, _ := json.Marshal(full[key])
						t.Logf("raw %s bytes=%d", key, len(body))
					}
					t.Errorf("opening status %d", result.status)
					continue
				}
				var data struct {
					Sessions     map[string]projection.Snapshot
					SessionsNext string `json:"sessions_next"`
				}
				if err := json.Unmarshal(result.raw, &data); err != nil {
					t.Fatal(err)
				}
				if _, ok := data.Sessions["fixture-0000"]; !ok {
					t.Fatal("chosen chat missing")
				}
				if !c.paired && n > 32 && data.SessionsNext == "" {
					t.Error("missing page cursor")
				}
				if c.paired {
					var shape map[string]json.RawMessage
					if err := json.Unmarshal(result.raw, &shape); err != nil {
						t.Fatal(err)
					}
					for _, key := range deviceStateKeys {
						if _, ok := shape[key]; !ok {
							t.Fatalf("old phone lost %q", key)
						}
					}
					if _, exists := shape["sessions_next"]; exists {
						t.Fatal("desktop cursor in phone response")
					}
					continue
				}
				for next := data.SessionsNext; next != ""; {
					rec := httptest.NewRecorder()
					s.sessions(rec, httptest.NewRequest(http.MethodGet, "/api/sessions?before="+url.QueryEscape(next), nil))
					var page struct {
						Sessions map[string]projection.Snapshot
						Next     string
					}
					if err := json.Unmarshal(rec.Body.Bytes(), &page); rec.Code != http.StatusOK || err != nil || len(page.Sessions) == 0 || len(page.Sessions) > desktopSessionPage {
						t.Fatalf("list page status %d, count %d, decode %v", rec.Code, len(page.Sessions), err)
					}
					for id, row := range page.Sessions {
						// The selected row is sent immediately even when
						// its list position falls in a later page.
						if _, exists := data.Sessions[id]; exists && id != "fixture-0000" {
							t.Fatalf("duplicate row %s", id)
						}
						data.Sessions[id] = row
					}
					next = page.Next
				}
				if len(data.Sessions) != n {
					t.Fatalf("list includes %d of %d chats", len(data.Sessions), n)
				}
			}
		})
	}
}
