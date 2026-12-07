package web

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"harness/internal/broker"
)

// Item 352 check 2: an answer that must go in parts is a waiting kind on the relay; the
// phone is answered with the error word, not with a delivery failure.
func TestAnAnswerInPartsOnTheRelaySaysDirectRouteRequired352(t *testing.T) {
	server := measuredServer(t, 1, 1)
	answer := server.appResponse("big", http.StatusOK, map[string]string{"text": strings.Repeat("x", appWireMax+1)})
	sent := 0
	returned := deliverPhoneAnswer(deviceSinkFunc(func([]byte) error { sent++; return broker.ErrDirectRouteRequired }), server, "big", answer, newPhoneStreamState())
	var response appResponseUnit
	if json.Unmarshal(returned, &response) != nil || response.Status != http.StatusConflict || string(response.Body) != `{"error":"direct_route_required"}` {
		t.Fatalf("answer = %.200s", returned)
	}
	if sent != 1 {
		t.Fatalf("%d parts were offered after the first was refused", sent)
	}
}

// Item 352 check 4: a mirrored chat's append goes through the holding send, so on the
// relay it waits for a direct route instead of being lost; any other unit does not.
type holdingSink struct{ delivered, held []string }

func (h *holdingSink) Deliver(unit []byte) error {
	h.delivered = append(h.delivered, string(unit))
	return nil
}
func (h *holdingSink) DeliverWhenDirect(unit []byte) error {
	h.held = append(h.held, string(unit))
	return nil
}

func TestAMirrorAppendUsesTheHoldingSend352(t *testing.T) {
	sink := &holdingSink{}
	var chosen deviceSink = sink
	for _, unit := range []map[string]any{
		{"v": 1, "kind": "request", "id": "m", "route": "chat.mirror", "body": map[string]any{}},
		{"v": 1, "kind": "event", "data": map[string]any{}},
	} {
		encoded, _ := appCanonical(unit)
		if err := mirrorSink(chosen, unit).Deliver(encoded); err != nil {
			t.Fatal(err)
		}
	}
	if len(sink.held) != 1 || !strings.Contains(sink.held[0], `"chat.mirror"`) || len(sink.delivered) != 1 {
		t.Fatalf("held=%v delivered=%v", sink.held, sink.delivered)
	}
}
