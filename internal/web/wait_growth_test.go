package web

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	attachmentfile "harness/internal/attachment"
	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/projection"
)

var waitMeasurementSink atomic.Uint64

func TestAttachmentStorageSearchDoesNotGrowWithStoredAttachments2pt(t *testing.T) {
	storeSearch := func(count int) (func(), string) {
		root := t.TempDir()
		connection := config.Defaults(root).Connections[0]
		for index := 0; index < count; index++ {
			content := []byte(fmt.Sprintf("stored-%d", index))
			if _, _, _, err := storeAttachment(root, "report.txt", content, &connection, attachmentfile.Text); err != nil {
				t.Fatal(err)
			}
		}
		var serial atomic.Uint64
		return func() {
			content := []byte(fmt.Sprintf("measured-%d", serial.Add(1)))
			if _, _, _, err := storeAttachment(root, "report.txt", content, &connection, attachmentfile.Text); err != nil {
				t.Fatal(err)
			}
		}, filepath.Join(root, "attachments", ".agentb-index")
	}
	smallSearch, smallIndex := storeSearch(30)
	largeSearch, largeIndex := storeSearch(3000)
	middle, largest, rounds, batch := interleavedSearchRatios(t, smallSearch, largeSearch, true)
	smallRecords, largeRecords := directoryEntries(t, smallIndex), directoryEntries(t, largeIndex)
	server := new(Server)
	extractText := func() {
		if _, _, _, err := server.extractAttachment(context.Background(), config.Connection{}, "", "", attachmentfile.Text, nil, new(string)); err != nil {
			t.Fatal(err)
		}
	}
	smallExtraction, largeExtraction := medianWait(extractText, nil), medianWait(extractText, nil)
	t.Logf("2pt interleaved search batch=%d middle=%.2fx largest_round=%.2fx rounds=%v; records small=%d large=%d; extraction small=%s large=%s", batch, middle, largest, rounds, smallRecords, largeRecords, smallExtraction, largeExtraction)
	if middle > 2 {
		t.Fatalf("attachment storage search grows with retained files: middle=%.2fx rounds=%v", middle, rounds)
	}
}

func TestAttachmentStorageGrowthMeasureDetectsLinearStandIn2pt(t *testing.T) {
	index := func(count int) string {
		root := t.TempDir()
		connection := config.Defaults(root).Connections[0]
		for item := range count {
			if _, _, _, err := storeAttachment(root, "report.txt", []byte(fmt.Sprintf("stand-in-%d", item)), &connection, attachmentfile.Text); err != nil {
				t.Fatal(err)
			}
		}
		return filepath.Join(root, "attachments", ".agentb-index")
	}
	linearSearch := func(directory string) func() {
		return func() {
			entries, err := os.ReadDir(directory)
			if err != nil {
				t.Fatal(err)
			}
			for _, entry := range entries {
				waitMeasurementSink.Add(uint64(len(entry.Name())))
			}
		}
	}
	middle, largest, rounds, batch := interleavedSearchRatios(t, linearSearch(index(30)), linearSearch(index(3000)), false)
	t.Logf("2pt linear-search stand-in batch=%d middle=%.2fx largest_round=%.2fx rounds=%v", batch, middle, largest, rounds)
	if middle <= 2 {
		t.Fatalf("attachment growth measure missed linear stand-in: middle=%.2fx rounds=%v", middle, rounds)
	}
}

func interleavedSearchRatios(t *testing.T, small, large func(), requireFloor bool) (float64, float64, []float64, int) {
	t.Helper()
	searchesPerTiming := 128
	if requireFloor {
		for timedSearches(searchesPerTiming, small) < 50*time.Millisecond {
			searchesPerTiming *= 2
		}
	}
	rounds := make([]float64, 0, 9)
	zeroes := 0
	for len(rounds) < cap(rounds) {
		smallTime := timedSearches(searchesPerTiming, small)
		largeTime := timedSearches(searchesPerTiming, large)
		if smallTime <= 0 || largeTime <= 0 {
			zeroes++
			if zeroes >= 3 {
				t.Fatalf("attachment search measurement clock returned zero three times")
			}
			continue
		}
		rounds = append(rounds, float64(largeTime)/float64(smallTime))
	}
	ordered := append([]float64(nil), rounds...)
	sort.Float64s(ordered)
	return ordered[len(ordered)/2], ordered[len(ordered)-1], rounds, searchesPerTiming
}

func timedSearches(count int, operation func()) time.Duration {
	started := time.Now()
	for range count {
		operation()
	}
	return time.Since(started)
}

func directoryEntries(t *testing.T, directory string) int {
	t.Helper()
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	return len(entries)
}

func TestProjectorSnapshotDoesNotWaitForActiveWriter2pr(t *testing.T) {
	store, writers, bus := projectionStore(t, 3000)
	read := func() { mustSnapshot(t, store, writers) }
	writer := func(stop <-chan struct{}, ready chan<- struct{}) {
		close(ready)
		for index := 0; ; index++ {
			select {
			case <-stop:
				return
			default:
				bus.Publish(events.New(events.MessageQueued, "main", "writer", map[string]any{"position": index + 1}))
			}
		}
	}
	alone := medianWait(read, nil)
	active := medianWait(read, writer)
	// Once the copy is gone both arms are below useful wall-clock resolution;
	// ratios of a few hundred nanoseconds only measure lock and timer jitter.
	// Ten microseconds is still three orders below the red 13.8 ms baseline.
	comparisonFloor := 10 * time.Microsecond
	t.Logf("2pr snapshot writer wait alone=%s active=%s ratio=%.2fx", alone, active, float64(active)/float64(max(alone, comparisonFloor)))
	if active > 2*max(alone, comparisonFloor) {
		t.Fatalf("snapshot waited for writer: alone=%s active=%s ratio=%.2fx", alone, active, float64(active)/float64(max(alone, comparisonFloor)))
	}
}

// Item 2pq: these are request waits, not throughput benchmarks. Each cell is the
// median of ten waits against an already-built store. The writer arm repeats the
// large read while one ordinary writer for that store is active.
func TestSevenMappedWaitsAtTwoStoredSizes2pq(t *testing.T) {
	type row struct {
		name         string
		small, large func()
		writer       func(<-chan struct{}, chan<- struct{})
	}
	rows := make([]row, 0, 7)

	smallSessions := projectionFixture(3, 300)
	largeSessions := projectionFixture(30, 3000)
	if len(smallSessions["chat-0"].Timeline) != 300 || len(largeSessions["chat-0"].Timeline) != 3000 {
		t.Fatal("timeline fixtures do not carry their stated bounds")
	}
	smallTimeline := timelineFixture(300)
	largeTimeline := timelineFixture(3000)
	readView := func(value projection.Snapshot) func() {
		return func() { waitMeasurementSink.Add(uint64(len(projection.SnapshotForRead(value).Timeline))) }
	}
	rows = append(rows, row{"timeline copy", readView(smallTimeline), readView(largeTimeline), busyCPU})

	smallStore, smallWriters, smallBus := projectionStore(t, 300)
	largeStore, largeWriters, largeBus := projectionStore(t, 3000)
	rows = append(rows, row{"projector snapshot", func() { mustSnapshot(t, smallStore, smallWriters) }, func() { mustSnapshot(t, largeStore, largeWriters) }, func(stop <-chan struct{}, ready chan<- struct{}) {
		close(ready)
		for index := 0; ; index++ {
			select {
			case <-stop:
				return
			default:
				largeBus.Publish(events.New(events.MessageQueued, "main", "writer", map[string]any{"position": index + 1}))
			}
		}
	}})
	_ = smallBus

	configRoot := t.TempDir()
	smallConfig := sizedConfig(t.TempDir(), 3)
	largeConfig := sizedConfig(t.TempDir(), 30)
	var saveSerial atomic.Uint64
	save := func(cfg config.Config, prefix string) func() {
		return func() {
			path := filepath.Join(configRoot, prefix+strconv.FormatUint(saveSerial.Add(1), 10)+".json")
			if err := cfg.Save(path); err != nil {
				t.Fatal(err)
			}
		}
	}
	rows = append(rows, row{"configuration mutation", save(smallConfig, "small-"), save(largeConfig, "large-"), func(stop <-chan struct{}, ready chan<- struct{}) {
		close(ready)
		for index := 0; ; index++ {
			select {
			case <-stop:
				return
			default:
				_ = os.WriteFile(filepath.Join(configRoot, fmt.Sprintf("writer-%d.json", index%2)), []byte("{}\n"), 0o600)
			}
		}
	}})

	stateRoot := t.TempDir()
	stateCfg := sizedConfig(stateRoot, 30)
	stateServer := newTestServer(t, &stateCfg, filepath.Join(stateRoot, "harness.json"), t.TempDir(), RuntimeRoots{Application: t.TempDir(), Data: t.TempDir(), Profile: t.TempDir(), Workspace: stateRoot}, events.NewBus())
	stateRead := func(sessions map[string]projection.Snapshot) func() {
		return func() { mustJSON(t, stateServer.snapshotWithSessions(sessions, false)) }
	}
	smallStateBytes := jsonSize(t, stateServer.snapshotWithSessions(smallSessions, false))
	largeStateBytes := jsonSize(t, stateServer.snapshotWithSessions(largeSessions, false))
	t.Logf("2pr state response scope=whole-timeline small_bytes=%d large_bytes=%d", smallStateBytes, largeStateBytes)
	rows = append(rows, row{"state/config read", stateRead(smallSessions), stateRead(largeSessions), busyCPU})

	attachmentRoot := t.TempDir()
	attachmentDir := filepath.Join(attachmentRoot, "attachments")
	if err := os.MkdirAll(attachmentDir, 0o700); err != nil {
		t.Fatal(err)
	}
	connection := largeConfig.Connections[0]
	seedAttachments(t, attachmentRoot, "small", 30, &connection)
	seedAttachments(t, attachmentRoot, "large", 300, &connection)
	var attachmentSerial atomic.Uint64
	store := func(name string) func() {
		return func() {
			_, _, _, err := storeAttachment(attachmentRoot, name+".txt", []byte("payload-"+strconv.FormatUint(attachmentSerial.Add(1), 10)), &connection, attachmentfile.Text)
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	rows = append(rows, row{"attachment upload/extraction", store("small"), store("large"), func(stop <-chan struct{}, ready chan<- struct{}) {
		close(ready)
		for index := 0; ; index++ {
			select {
			case <-stop:
				return
			default:
				_ = os.WriteFile(filepath.Join(attachmentDir, fmt.Sprintf("writer-%d.tmp", index%2)), []byte("x"), 0o600)
			}
		}
	}})

	diagnosticsRoot := t.TempDir()
	smallLog := filepath.Join(diagnosticsRoot, "small.log")
	largeLog := filepath.Join(diagnosticsRoot, "large.log")
	writeLines(t, smallLog, 300)
	writeLines(t, largeLog, 3000)
	redactor := newRedactor(diagnosticsRoot, stateServer.roots.Application)
	rows = append(rows, row{"diagnostics export", func() { _ = redactor.tail(smallLog, diagnosticsLogTail) }, func() { _ = redactor.tail(largeLog, diagnosticsLogTail) }, func(stop <-chan struct{}, ready chan<- struct{}) {
		file, err := os.OpenFile(largeLog, os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Error(err)
			close(ready)
			return
		}
		defer file.Close()
		close(ready)
		for {
			select {
			case <-stop:
				return
			default:
				_, _ = file.WriteString("writer diagnostic line\n")
			}
		}
	}})

	rows = append(rows, row{"page startup to state", stateRead(smallSessions), stateRead(largeSessions), busyCPU})

	for _, item := range rows {
		small := medianWait(item.small, nil)
		large := medianWait(item.large, nil)
		writer := medianWait(item.large, item.writer)
		ratio := float64(large) / float64(max(small, time.Nanosecond))
		t.Logf("2pq wait %-28s small=%s large=%s ratio=%.2fx writer=%s", item.name, small, large, ratio, writer)
	}
}

func medianWait(operation func(), writer func(<-chan struct{}, chan<- struct{})) time.Duration {
	samples := make([]time.Duration, 10)
	for index := range samples {
		var stop chan struct{}
		var finished chan struct{}
		if writer != nil {
			stop = make(chan struct{})
			ready := make(chan struct{})
			finished = make(chan struct{})
			go func() { writer(stop, ready); close(finished) }()
			<-ready
		}
		started := time.Now()
		for repeat := 0; repeat < 3; repeat++ {
			operation()
		}
		samples[index] = time.Since(started) / 3
		if stop != nil {
			close(stop)
			<-finished
		}
	}
	sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
	return (samples[4] + samples[5]) / 2
}

func busyCPU(stop <-chan struct{}, ready chan<- struct{}) {
	close(ready)
	for value := uint64(1); ; value++ {
		select {
		case <-stop:
			return
		default:
			_ = value * 33
		}
	}
}

func projectionFixture(chats, eventsPerChat int) map[string]projection.Snapshot {
	result := make(map[string]projection.Snapshot, chats)
	for chat := 0; chat < chats; chat++ {
		timeline := make([]events.Event, eventsPerChat)
		for index := range timeline {
			timeline[index] = events.New(events.ToolResult, fmt.Sprintf("chat-%d", chat), "run", map[string]any{"call_id": index, "result": "fixture"})
		}
		id := fmt.Sprintf("chat-%d", chat)
		result[id] = projection.Snapshot{SchemaVersion: projection.SchemaVersion, Complete: true, ID: id, Label: id, Timeline: timeline}
	}
	return result
}

func timelineFixture(count int) projection.Snapshot {
	timeline := make([]events.Event, count)
	text := strings.Repeat("x", 512)
	for index := range timeline {
		timeline[index] = events.New(events.ToolResult, "main", "run", map[string]any{"call_id": index, "result": text})
	}
	return projection.Snapshot{SchemaVersion: projection.SchemaVersion, Complete: true, ID: "main", Timeline: timeline}
}

func projectionStore(t *testing.T, count int) (*projection.Store, *events.Writers, *events.Bus) {
	t.Helper()
	writers, err := events.NewWriters(filepath.Join(t.TempDir(), "logs"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writers.Close() })
	if _, err := writers.OpenSession("main"); err != nil {
		t.Fatal(err)
	}
	store := projection.NewStore()
	bus := events.NewBus()
	bus.SetDurableSink(writers.WriteRecord, store.Apply, store.MarkStale)
	bus.Publish(events.New(events.SessionCreated, "main", "", map[string]any{"session": map[string]any{"id": "main", "label": "main", "run": map[string]any{"status": "idle"}, "tools": []any{}, "messages": []any{}}}))
	for index := 0; index < count; index++ {
		bus.Publish(events.New(events.MessageQueued, "main", "run", map[string]any{"position": index + 1}))
	}
	return store, writers, bus
}

func mustSnapshot(t *testing.T, store *projection.Store, _ *events.Writers) {
	t.Helper()
	_ = store.CurrentSnapshot()
}
func mustJSON(t *testing.T, value any) {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	waitMeasurementSink.Add(uint64(len(data)))
}

func jsonSize(t *testing.T, value any) int {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return len(data)
}

func sizedConfig(workspace string, connections int) config.Config {
	cfg := config.Defaults(workspace)
	base := cfg.Connections[0]
	cfg.Connections = make([]config.Connection, connections)
	for index := range cfg.Connections {
		cfg.Connections[index] = base
		if index > 0 {
			cfg.Connections[index].ID = fmt.Sprintf("fixture-%d", index)
			cfg.Connections[index].Label = fmt.Sprintf("Fixture %d", index)
		}
	}
	return cfg
}

func seedAttachments(t *testing.T, root, stem string, count int, connection *config.Connection) {
	t.Helper()
	for index := 1; index <= count; index++ {
		if _, _, _, err := storeAttachment(root, stem+".txt", []byte(strconv.Itoa(index)), connection, attachmentfile.Text); err != nil {
			t.Fatal(err)
		}
	}
}
func writeLines(t *testing.T, path string, count int) {
	t.Helper()
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	for index := 0; index < count; index++ {
		_, _ = fmt.Fprintf(file, "diagnostic line %d fixture words\n", index)
	}
}
