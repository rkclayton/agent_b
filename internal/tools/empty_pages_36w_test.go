package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"harness/internal/config"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestEmptyPages36w(t *testing.T) {
	for _, tc := range []struct {
		name       string
		pages      []string
		numbered   bool
		state      string
		emptyPages int
		allEmpty   bool
		row        bool
	}{
		{"empty then row", []string{`{"items":[],"next":"p2"}`, `{"items":[{"id":7}]}`}, false, "complete", 1, false, true},
		{"empty final", []string{`{"items":[]}`}, false, "complete", 1, true, false},
		{"three empty then row", []string{`{"items":[],"next":"p2"}`, `{"items":[],"next":"p3"}`, `{"items":[],"next":"p4"}`, `{"items":[{"id":7}]}`}, false, "complete", 3, false, true},
		{"empty repeated cursor", []string{`{"items":[],"next":"p2"}`, `{"items":[],"next":"p2"}`}, false, "partial", 2, true, false},
		{"multiple cursors", []string{`{"items":[],"pages":[{"next":"p2"},{"next":"p3"}]}`}, false, "partial", 0, false, false},
		{"numbered final empty", []string{`{"items":[{"id":7}]}`, `{"items":[]}`}, true, "complete", 1, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				i := int(calls.Add(1)) - 1
				if i >= len(tc.pages) {
					t.Error("unexpected request")
					http.Error(w, "extra", 500)
					return
				}
				value := r.URL.Query().Get("page")
				want := ""
				if tc.numbered {
					want = fmt.Sprint(i + 1)
				} else if i > 0 {
					want = fmt.Sprintf("p%d", i+1)
				}
				if value != want {
					t.Errorf("page=%q want %q", value, want)
				}
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, tc.pages[i])
			}))
			defer srv.Close()
			tool := NewCallService(map[string]config.Service{"fixture": {Kind: "http", BaseURL: srv.URL, Auth: "none", AllowedMethods: []string{"GET"}, TimeoutS: 5, MaxBodyKB: 64}})
			page := map[string]any{"param": "page"}
			if !tc.numbered {
				page["cursor"] = "next"
				if tc.name == "multiple cursors" {
					page["cursor"] = "pages[].next"
				}
			}
			d := tool.CallDetailed(context.Background(), nil, map[string]any{"service": "fixture", "reads": map[string]any{"path": "items", "page": page}})
			var receipt struct {
				Targets []struct {
					State, Reason string
					Empty         bool
					Pages         int
					EmptyPages    int `json:"empty_pages"`
				}
			}
			if d.Err != nil || json.Unmarshal([]byte(d.Content), &receipt) != nil || len(receipt.Targets) != 1 {
				t.Fatal(d.Err, d.Content)
			}
			target := receipt.Targets[0]
			hasRow := strings.Contains(d.Content, `"id":7`)
			t.Logf("calls=%d state=%s rowsPresent=%t empty=%t", calls.Load(), target.State, hasRow, target.Empty)
			if int(calls.Load()) != len(tc.pages) || target.State != tc.state || target.Pages != len(tc.pages) || target.EmptyPages != tc.emptyPages || target.Empty != tc.allEmpty || hasRow != tc.row {
				t.Errorf("unexpected target %+v", target)
			}
			wantReason := ""
			switch tc.name {
			case "empty repeated cursor":
				wantReason = "empty page repeated its cursor"
			case "multiple cursors":
				wantReason = "page returned multiple cursors"
			}
			if target.Reason != wantReason {
				t.Errorf("reason %q", target.Reason)
			}
		})
	}
}
