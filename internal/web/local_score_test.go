package web

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"harness/internal/config"
)

func TestLocalScoreMeasuresStreamingAndKeepsUnknownUnknown3cx(t *testing.T) {
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"one\"}}]}\n\n")
		w.(http.Flusher).Flush()
		time.Sleep(20 * time.Millisecond)
		fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\" two\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":20,\"completion_tokens\":2}}\n\ndata: [DONE]\n\n")
	}))
	defer model.Close()
	s := &Server{}
	connection := config.Connection{BaseURL: model.URL, Model: "fixture", RequestTimeoutS: 5}
	if _, err := s.localScore(context.Background(), connection, &config.Measurement{BriefsRun: 9, ContextWindow: 32768}); err == nil {
		t.Fatal("incomplete tool test scored")
	}
	// The real available-memory counter is part of the measurement, so a host
	// without that counter must report unavailable instead of a fabricated score.
	result, err := s.localScore(context.Background(), connection, &config.Measurement{BriefsRun: 10, Passed: 8, ContextWindow: 32768})
	if err != nil {
		t.Fatal(err)
	}
	if result.Formula != 1 || result.Context != 32768 || result.Tools != 8 || result.Speed <= 0 || result.FirstAnswer < 0 || result.Memory < 0 || result.Value < 0 || result.Value > 100 {
		t.Fatalf("score=%+v", result)
	}
}
