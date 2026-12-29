package connections

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"harness/internal/config"
)

func TestRouterLimits768(t *testing.T) {
	var fallback, unknown atomic.Bool
	var reads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Error("non-read request")
			http.Error(w, "unexpected", 400)
			return
		}
		switch r.URL.Path {
		case "/v1/models":
			if unknown.Load() {
				fmt.Fprint(w, `{"data":[{"id":"first +/x"},{"id":"second"}]}`)
				return
			}
			fmt.Fprint(w, `{"data":[{"id":"first +/x","context_length":131072,"meta":{"n_ctx_train":262144}},{"id":"second","max_model_len":65536,"max_context_length":262144}]}`)
		case "/props":
			q := r.URL.Query()
			n := map[string]int{"first +/x": 32768, "second": 49152}[q.Get("model")]
			if n == 0 || q.Get("autoload") != "false" {
				t.Error("missing model or autoload control")
				http.NotFound(w, r)
				return
			}
			reads.Add(1)
			if fallback.Load() {
				http.NotFound(w, r)
				return
			}
			fmt.Fprintf(w, `{"default_generation_settings":{"n_ctx":%d},"total_slots":2}`, n)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
		}
	}))
	defer server.Close()
	c := NewChecks()
	c.Deps = func() Deps { return Deps{} }
	for _, tc := range []struct {
		id         string
		slot, list int
	}{{"first +/x", 32768, 131072}, {"second", 49152, 65536}} {
		unknown.Store(false)
		fallback.Store(false)
		conn := config.Connection{ID: "router", BaseURL: server.URL + "/v1", Model: tc.id}
		conn.Context.NCtx = 200000
		h := c.Check(t.Context(), conn)
		if h.Window != tc.slot || h.ModelMax != 262144 || !h.WindowCurrent || h.Lamp != "amber" || h.ReportedSlots != 2 {
			t.Errorf("props %+v", h)
		}
		if got := ServerContextWindow(t.Context(), &conn); got != tc.slot {
			t.Errorf("setup %d", got)
		}
		if got := ProposedValues(t.Context(), &conn, []string{"first +/x", "second"}); got["n_ctx"] != tc.slot {
			t.Errorf("proposal %v", got)
		}
		fallback.Store(true)
		h = c.Check(t.Context(), conn)
		if h.Window != tc.list || !h.WindowCurrent || conn.Context.NCtx != 200000 {
			t.Errorf("list %+v", h)
		}
		unknown.Store(true)
		last := c.Check(t.Context(), conn)
		if last.Window != tc.list || last.WindowCurrent || last.WindowAt != h.WindowAt {
			t.Errorf("last %+v", last)
		}
	}
	if reads.Load() != 10 {
		t.Fatalf("model-specific requests %d", reads.Load())
	}
}
