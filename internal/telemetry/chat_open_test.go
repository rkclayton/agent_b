package telemetry

import "testing"

func TestChatOpenOnlyAdmittedFields847(t *testing.T) {
	class, ok := Classify("chat.open")
	data := map[string]any{"ms": int64(128), "source": "cache", "status": "ok", "chat": "private"}
	for _, field := range Proposed["chat.open"] {
		data[field] = "withheld"
	}
	wire := Pick(class, data)
	if !ok || len(wire) != 3 || wire["ms"] != int64(128) || wire["source"] != "cache" || wire["status"] != "ok" {
		t.Fatal(wire)
	}
}
