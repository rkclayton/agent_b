package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"harness/internal/broker"
	"harness/internal/projection"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPhoneOpenHandoff847(t *testing.T) {
	server := measuredServer(t, 1, 1)
	host := &BrokerClient{pairingLog: filepath.Join(t.TempDir(), "pairing.log")}
	trace := func(line string) { host.recordSession(broker.Pairing{}, line) }
	entered, release := make(chan struct{}), make(chan struct{})
	server.projector.SeedChatList(projection.Snapshot{ID: "s7"}, func() (projection.Snapshot, error) {
		close(entered)
		<-release
		return projection.Snapshot{ID: "s7", Cursor: projection.Cursor{Generation: "abc", Offset: 42}}, nil
	})
	open := func(id string) int {
		var o phoneOpening
		raw := []byte(fmt.Sprintf(`{"v":1,"kind":"request","id":"%s","route":"chat.open","body":{"session_id":"%s"}}`, id, id))
		var req appRequestUnit
		_ = json.Unmarshal(raw, &req)
		live := newPhoneStreamState()
		start := time.Now()
		answer := server.dispatchMeasured("device", raw, live, &o)
		ready := time.Since(start)
		result := deliverPhoneAnswer(deviceSinkFunc(func([]byte) error { return nil }), server, id, answer, live)
		o.record(server, trace, req, answer, result, "lan", ready, time.Since(start))
		var unit appResponseUnit
		_ = json.Unmarshal(answer, &unit)
		return unit.Status
	}
	large, small := make(chan int, 1), make(chan int, 1)
	go func() { large <- open("s7") }()
	<-entered
	go func() { small <- open("chat-0") }()
	select {
	case status := <-small:
		if status != 200 {
			t.Error(status)
		}
	case <-time.After(3 * time.Second):
		t.Error("second chat waited for first")
	}
	close(release)
	if status := <-large; status != 200 {
		t.Fatal(status)
	}
	log, err := os.ReadFile(host.pairingLog)
	if err != nil || bytes.Count(log, []byte("outcome=sent status=ok")) != 2 || !bytes.Contains(log, []byte("chat=s7 route=lan sent=screen bytes=")) || bytes.Contains(log, []byte("chat-0")) {
		t.Fatalf("%v %s", err, log)
	}
	t.Log(string(log))
}
