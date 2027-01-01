package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"time"

	"harness/internal/events"
	"harness/internal/telemetry"
)

type phoneOpening struct{ source string }

var localChatNumber = regexp.MustCompile(`^s[0-9]{1,20}$`)

// Record after submitting the response so that accounting never delays the cut.
// A returned unit goes back to the transport for delivery outside this handler.
func (o phoneOpening) record(s *Server, trace func(string), request appRequestUnit, answer, result []byte, route string, ready, handed time.Duration) {
	var asked struct {
		ID string `json:"session_id"`
	}
	_ = json.Unmarshal(request.Body, &asked)
	chat := asked.ID
	if !localChatNumber.MatchString(chat) {
		chat = "none"
	}
	var reply struct {
		Status int `json:"status"`
		Body   struct {
			Snapshot *struct{}  `json:"snapshot"`
			Patches  []struct{} `json:"patches"`
		} `json:"body"`
	}
	status, sent, outcome := "error", "none", "rejected"
	if json.Unmarshal(answer, &reply) == nil && reply.Status == http.StatusOK {
		status, outcome = "ok", "sent"
		switch {
		case reply.Body.Snapshot != nil:
			sent = "screen"
		case len(reply.Body.Patches) > 0:
			sent = "patches"
		default:
			sent = "unchanged"
		}
		if result != nil {
			var fallback struct {
				Status int `json:"status"`
			}
			_ = json.Unmarshal(result, &fallback)
			switch fallback.Status {
			case http.StatusOK:
				outcome = "returned"
			case http.StatusConflict:
				status, outcome = "error", "direct_required"
			default:
				status, outcome = "error", "failed"
			}
		}
	} else if reply.Status == http.StatusNotFound {
		status = "not_loaded"
	}
	if trace != nil {
		trace(fmt.Sprintf("chat.open chat=%s route=%s sent=%s bytes=%d ready_ms=%d handoff_ms=%d outcome=%s status=%s", chat, route, sent, len(answer), ready.Milliseconds(), handed.Milliseconds(), outcome, status))
	}
	record := chatOpenRecord(handed, o.source, status, "phone")
	record["route"], record["sent"], record["bytes"] = route, sent, len(answer)
	record["ready_ms"], record["handoff_ms"], record["outcome"] = ready.Milliseconds(), handed.Milliseconds(), outcome
	s.queueRunTelemetry(events.ChatOpen, telemetry.WithoutProposed(events.ChatOpen, record))
}
