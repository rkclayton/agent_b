package web

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"harness/internal/broker"
	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/operatorfiles"
	"harness/internal/projection"
	"harness/internal/telemetry"
)

const logBatch802 = `{"v":1,"kind":"phone.log","lines":[{"at":"2026-12-31T04:00:01.456Z","event":"gap","route":"direct","session":"s17","address":"192.0.2.1","offset":41318,"ms":43}]}`
const stopLog802 = `{"v":1,"kind":"phone.log","enabled":false,"lines":[]}`

func TestPhoneLogPairedWire802(t *testing.T) {
	root := t.TempDir()
	host, err := NewBrokerClient("ws://127.0.0.1:1", root)
	if err != nil {
		t.Fatal(err)
	}
	offline := func(context.Context) (broker.Transport, error) { return nil, errors.New("offline") }
	host.dial = offline
	server, _, writers, _, _, _ := consoleServer(t)
	defer writers.Close()
	host.server = server
	defer host.closePhoneRemovalWorker()
	identity := broker.Identity{SigningSeed: bytes.Repeat([]byte{3}, 32), Agreement: bytes.Repeat([]byte{4}, 32)}
	id := bytes.Repeat([]byte{1}, 16)
	pairing := broker.Pairing{PairingID: id, DeviceKeyID: identity.KeyID(), DeviceSigning: identity.SigningPublic(), DeviceAgreement: identity.AgreementPublic()}
	host.pairing, host.device = &pairing, "phone"
	host.EnableLAN(func() (bool, error) { return true, nil }, nil, nil, nil)
	host.lan.listen = func(string, string) (net.Listener, error) { return net.Listen("tcp4", "127.0.0.1:0") }
	host.startSession(pairing)
	defer func() { host.mu.Lock(); host.stopSessionLocked(); done := host.sessionDone; host.mu.Unlock(); <-done }()
	phone := broker.NewDeviceClient(identity, broker.Pairing{PairingID: id, DeviceKeyID: host.identity.KeyID(), DeviceSigning: host.identity.SigningPublic(), DeviceAgreement: host.identity.AgreementPublic()})
	phone.EnableDirect("")
	phone.SetLAN([]string{host.lan.listener.Addr().String()}, nil)
	defer phone.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	ready := make(chan struct{}, 2)
	phone.OnRoute(func(route string) {
		if route == broker.RouteLAN {
			ready <- struct{}{}
		}
	})
	if err = phone.Connect(ctx, offline, func([]byte) {}, func(string) {}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ready:
	case <-ctx.Done():
		t.Fatal("phone did not connect")
	}
	read := func(file, part string) string {
		for {
			data, _ := os.ReadFile(file)
			if bytes.Contains(data, []byte(part)) {
				return string(data)
			}
			select {
			case <-ctx.Done():
				t.Fatalf("missing %q", part)
			case <-time.After(10 * time.Millisecond):
			}
		}
	}
	send := func(unit string) {
		if err := phone.Send(ctx, []byte(unit)); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(root, "logs", "phone-01010101.log")
	// Simulate a profile switch after the encrypted link was established.
	server.phone.Access.SetPeer("different-profile")
	send(`{"v":1,"kind":"request","id":"1","route":"chat.create","body":{"folder":"secret-name.txt","label":"secret-body"}}`)
	line := read(host.pairingLog, "route=chat.create status=403 error=chat_scope_required ms=")
	if strings.Contains(line, "secret-") {
		t.Fatal("body in pairing log")
	}
	if _, err = os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("file with switch off")
	}
	send(logBatch802)
	send(`{"v":1,"kind":"request","id":"2","route":"chat.open","body":{"session_id":"s17","have":{"generation":"secret-file.txt","offset":8}}}`)
	send(strings.Replace(logBatch802, `"gap"`, `"resync"`, 1))
	log := read(path, "event=resync")
	first, middle, last := strings.Index(log, "event=gap"), strings.Index(log, "pc read session=s17 route=chat.open"), strings.Index(log, "event=resync")
	if first < 0 || middle < first || last < middle || !strings.Contains(log, "pc route selected=lan") || !strings.Contains(log, "phone at=2026-12-31T04:00:01.456Z") || strings.Contains(log, "secret-") {
		t.Fatal("private log content or order")
	}
	send(stopLog802)
	send(`{"v":1,"kind":"request","id":"3","route":"chat.move","body":{"session_id":"s17","folder":"secret-folder"}}`)
	read(host.pairingLog, "session=s17 route=chat.move")
	if host.openChat.journal.active() {
		t.Fatal("remained enabled")
	}
}

func TestPhoneJournalPrivacyAndRetention802(t *testing.T) {
	server, _, writers, _, cfg, root := consoleServer(t)
	defer writers.Close()
	c := &BrokerClient{pairingLog: filepath.Join(root, "logs", "pairing.log")}
	j := newPhoneJournal(c, make([]byte, 16))
	now := time.Now()
	j.receive([]byte(logBatch802), now)
	for _, bad := range []string{`"event":"secret-key"`, `"event":"join","message":"secret-text"`, `"event":"join","address":"secret-file.txt"`, `"event":"join","session":"secret-token"`} {
		raw := strings.Replace(logBatch802, `"event":"gap"`, bad, 1)
		if strings.Contains(bad, "address") {
			raw = strings.Replace(raw, `,"address":"192.0.2.1"`, "", 1)
		}
		if strings.Contains(bad, "session") {
			raw = strings.Replace(raw, `,"session":"s17"`, "", 1)
		}
		j.receive([]byte(raw), now)
	}
	if j.invalid.Load() != 4 {
		t.Fatal("invalid phone line accepted")
	}
	j.join("snapshot", "s17", projection.Cursor{Generation: "secret-file.txt", Offset: 981})
	for _, route := range []string{"message", "chat.create", "chat.delete", "chat.archive", "chat.permissions", "approve", "stop", "chat.folder.add", "chat.folder.remove", "chat.folder.browse", "resync"} {
		j.request(appRequestUnit{Kind: "request", Route: route, Body: json.RawMessage(`{"text":"secret-message","key":"secret-key","session_id":"s17","name":"secret-file.txt","have":{"generation":"secret-file.txt","offset":1}}`)}, []byte(`{"status":400,"body":{"error":"secret-message"}}`), now)
	}
	for len(j.queue) > 0 {
		j.write(<-j.queue)
	}
	audit, err := os.ReadFile(c.pairingLog)
	if err != nil {
		t.Fatal(err)
	}
	detail, err := os.ReadFile(j.path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(audit, []byte("secret-")) || bytes.Contains(detail, []byte("secret-")) || !bytes.Contains(detail, []byte("session=s17 cursor=")) || bytes.Count(audit, []byte("request session=s17")) != 10 {
		t.Fatal("bad log projection")
	}
	assertPrivate := func(data []byte) {
		for _, tag := range []string{"192.0.2.1", "41318", "phone-00000000.log", "secret-", "phone at=2026-12-31"} {
			if bytes.Contains(data, []byte(tag)) {
				t.Fatalf("leak of %s", tag)
			}
		}
	}
	export, err := json.Marshal(server.diagnosticsExport())
	if err != nil {
		t.Fatal(err)
	}
	assertPrivate(export)
	bundle, err := server.feedbackArchive("main", "r1", "answer", "question")
	if err != nil {
		t.Fatal(err)
	}
	zipFile, err := zip.NewReader(bytes.NewReader(bundle), int64(len(bundle)))
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range zipFile.File {
		r, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(r)
		r.Close()
		if err != nil {
			t.Fatal(err)
		}
		assertPrivate(data)
	}
	var batch []byte
	sender := telemetry.New(telemetry.Options{DataRoot: root, Synthetic: true, InstallID: telemetry.NewInstallID(), Transport: func(_ context.Context, data []byte) error { batch = bytes.Clone(data); return nil }})
	if sender.Observe("phone.log", now.Format(time.RFC3339Nano), map[string]any{"lines": string(detail)}) {
		t.Fatal("private unit accepted for upload")
	}
	sender.Observe(events.RunStopped, now.Format(time.RFC3339Nano), map[string]any{"reason": "done", "turns": 1, "phone.log": string(detail)})
	sender.Flush()
	sender.Close()
	if len(batch) == 0 {
		t.Fatal("missing control batch")
	}
	assertPrivate(batch)
	storage := operatorfiles.New(root, filepath.Dir(j.path), func() config.Config { return *cfg })
	_, total, err := storage.StorageUsage(t.Context())
	if err != nil || total < int64(len(detail)) {
		t.Fatal("usage missing")
	}
	old := now.Add(-90 * 24 * time.Hour)
	for _, path := range []string{j.path, j.path + ".1"} {
		if err := os.WriteFile(path, detail, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
	}
	removed, err := storage.ApplyRetention()
	if err != nil || len(removed) != 2 {
		t.Fatalf("retention %d %v", len(removed), err)
	}
}

func TestPhoneJournalBounds802(t *testing.T) {
	c := &BrokerClient{pairingLog: filepath.Join(t.TempDir(), "logs", "pairing.log")}
	j := newPhoneJournal(c, make([]byte, 16))
	now := time.Now()
	full := []byte(logBatch802 + strings.Repeat(" ", phoneLogUnit-len(logBatch802)))
	if j.receive(append(full, ' '), now) || j.active() {
		t.Fatal("oversize unit")
	}
	for range phoneLogHour / phoneLogUnit {
		j.receive(full, now)
	}
	if len(j.queue) != 32 {
		t.Fatal("full allowance")
	}
	again := newPhoneJournal(c, make([]byte, 16))
	if again.receive(full, now.Add(59*time.Minute)) || again.active() {
		t.Fatal("reconnect reset the budget")
	}
	if !again.receive(full, now.Add(61*time.Minute)) {
		t.Fatal("old allowance did not expire")
	}
	for range phoneLogQueue {
		j.detail("join")
	}
	if len(j.queue) != phoneLogQueue || j.dropped.Load() != 32 {
		t.Fatal("queue bound")
	}
	if err := os.MkdirAll(filepath.Dir(j.path), 0700); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{j.path, j.path + ".1"} {
		if err := os.WriteFile(file, bytes.Repeat([]byte{'z'}, phoneLogFile), 0600); err != nil {
			t.Fatal(err)
		}
	}
	start := time.Now()
	for len(j.queue) > 0 {
		j.write(<-j.queue)
	}
	t.Logf("rotated at 4 MiB with 4 MiB prior, drained %d records in %s", phoneLogQueue, time.Since(start))
	for _, file := range []string{j.path, j.path + ".1"} {
		info, err := os.Stat(file)
		if err != nil || info.Size() > phoneLogFile || info.Size() == 0 {
			t.Fatal("rotation")
		}
	}
	if _, err := os.Stat(j.path + ".2"); !os.IsNotExist(err) {
		t.Fatal("third generation")
	}
	j.path = filepath.Dir(j.path)
	j.write(phoneRecord{at: now, value: "refused"})
	if j.writeErrors.Load() != 1 {
		t.Fatal("failure discarded")
	}
}
