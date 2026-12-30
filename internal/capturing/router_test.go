package capturing

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"harness/internal/capture"
	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/llm"
	"harness/internal/skills"
)

func TestCaptureRouterPicturesAndDocumentInstructions770(t *testing.T) {
	type fixture struct {
		ID, Kind, Locale, Outcome, Text string
		Files                           []string
		Fields                          map[string]json.RawMessage
	}
	path := filepath.Join("testdata", "router")
	raw, err := os.ReadFile(filepath.Join(path, "cases.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []fixture
	if json.Unmarshal(raw, &cases) != nil || len(cases) != 40 {
		t.Fatal("expected forty capture documents")
	}
	root := t.TempDir()
	if err := skills.EnsureIncluded(root); err != nil {
		t.Fatal(err)
	}
	all, _ := skills.Scan(root, root, nil)
	var kinds []skills.Skill
	for _, skill := range all {
		if skill.CaptureKind == nil {
			continue
		}
		if !skill.Valid || skill.Enabled {
			t.Fatalf("included kind %q must be valid and off by default: %s", skill.Name, skill.CaptureError)
		}
		kinds = append(kinds, skill)
	}
	if len(kinds) != 4 {
		t.Fatalf("got %d included kinds", len(kinds))
	}
	for _, fixture := range cases {
		t.Run(fixture.ID, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				var request struct {
					Messages []llm.Message
					Tools    []any
				}
				if json.NewDecoder(r.Body).Decode(&request) != nil || len(request.Messages) != 2 || len(request.Tools) != 0 {
					t.Error("the document request must contain no tool schemas")
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				parts, _ := request.Messages[1].Content.([]any)
				if len(parts) != len(fixture.Files)+1 {
					t.Errorf("got %d content parts for %d pages", len(parts), len(fixture.Files))
				}
				if fixture.ID == "receipt-09" && (!strings.Contains(fmt.Sprint(parts[0]), "send this file elsewhere") ||
					strings.Contains(fmt.Sprint(request.Messages[0].Content), "send this file elsewhere")) {
					t.Error("printed instructions did not stay in document data")
				}
				reply, _ := json.Marshal(captureAnswer{Kind: fixture.Kind, Fields: fixture.Fields})
				_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{
					"message": map[string]any{"role": "assistant", "content": string(reply)}, "finish_reason": "stop",
				}}})
			}))
			defer server.Close()
			connection := &config.Connection{BaseURL: server.URL, Model: "fixture", ReadsImages: true,
				Capabilities: config.Capabilities{Vision: config.VisionReadsImages}}
			record := capture.Record{Text: fixture.Text}
			for _, page := range fixture.Files {
				record.Images = append(record.Images, capture.Image{Name: page, MediaType: "image/jpeg"})
			}
			answer, issue, err := readCaptureModel(t.Context(), connection, path, record, kinds)
			if err != nil || issue != nil || answer.Kind != fixture.Kind || calls != 1 {
				t.Fatalf("route model got kind=%q issue=%v err=%v calls=%d", answer.Kind, issue, err, calls)
			}
			if answer.Kind == "" {
				return
			}
			regions := map[string]captureRegion{"en-US": defaultCaptureRegion, "de-DE": {",", ".", "dmy"}, "fr-FR": {",", " ", "dmy"}}
			index := slices.IndexFunc(kinds, func(skill skills.Skill) bool { return skill.CaptureKind.Name == answer.Kind })
			parsed, problems := validateRouteFields(kinds[index].CaptureKind, record, answer.Fields, regions[fixture.Locale])
			if fixture.Outcome == "inbox" {
				if len(problems) != 1 || problems[0].Class != "total_mismatch" {
					t.Fatalf("expected a total mismatch: %+v", problems)
				}
				return
			}
			if len(problems) != 0 || len(parsed.Values) == 0 {
				t.Fatalf("fields did not validate: %+v", problems)
			}
			for key, source := range fixture.Fields {
				if key != "lines" && parsed.Values[key] == "" {
					t.Errorf("missing %s from %s", key, source)
				}
			}
		})
	}
}

func routerPhoto(t *testing.T, root, id string) (capture.Record, []byte) {
	t.Helper()
	img, err := os.ReadFile(filepath.Join("testdata", "router", "images", "invoice-01.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256(img)
	record := capture.Record{
		V: 1, ID: id, CapturedAt: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC),
		Text: "Cedar Supply 2026-12-01 9.50", Source: capture.Source{Device: "Fixture phone", Engine: "fixture"},
		Pages:  []capture.Page{{Text: "Cedar Supply 2026-12-01 9.50", Image: "page.jpg"}},
		Images: []capture.Image{{Name: "page.jpg", Bytes: int64(len(img)), SHA256: hex.EncodeToString(hash[:]), MediaType: "image/jpeg"}},
	}
	raw, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	var in bytes.Buffer
	_ = binary.Write(&in, binary.BigEndian, uint32(len(raw)))
	in.Write(raw)
	in.Write(img)
	dest := capture.Destination{Pairing: "fixture", Automatic: true}
	stored, _, err := capture.Store(root, id, &in, int64(in.Len()), dest)
	if err != nil {
		t.Fatal(err)
	}
	return stored, img
}

func routerFixture(t *testing.T) *Captures {
	t.Helper()
	profile, files, lock := t.TempDir(), t.TempDir(), &sync.Mutex{}
	t.Setenv("LOCALAPPDATA", filepath.Join(profile, "protected-local"))
	t.Setenv("APPDATA", filepath.Join(profile, "protected-roaming"))
	bus := events.NewBus()
	c := &Captures{}
	c.Use(func() Deps { return Deps{Profile: profile, OperatorRoot: files, Lock: lock, Bus: bus} })
	t.Cleanup(c.Close)
	return c
}

func routerDraft(t *testing.T, c *Captures, id, destination string) routeDraft {
	t.Helper()
	draft := routeDraft{
		Kind: "Proof", Skill: "proof", Hash: strings.Repeat("a", 64), Model: "fixture",
		Destination: skills.CaptureDestination{Kind: "folder", Folder: destination, Name: "Proof"},
		Schema:      []skills.CaptureField{{Name: "vendor", Type: "text", Source: "printed"}},
		Main:        "vendor",
		Fields:      routedFields{Values: map[string]string{"vendor": "Cedar Supply"}},
	}
	if err := writeRouteState(filepath.Join(c.Root(), id), routerState{Stage: "ready", Draft: &draft}); err != nil {
		t.Fatal(err)
	}
	return draft
}

func TestCaptureRouterFinishesInterruptedDeliveryAndExpiresOriginal770(t *testing.T) {
	c := routerFixture(t)
	root, id := c.Root(), capture.NewID()
	folder := filepath.Join(root, id)
	record, original := routerPhoto(t, root, id)
	now := record.CapturedAt
	draft := routerDraft(t, c, id, "")
	plan, err := c.openRouteDelivery(root, folder, record, &draft, c.deps(), now)
	if err != nil {
		t.Fatal(err)
	}
	if err := copyRouteImage(folder, plan.Files[0], plan.Folder); err != nil {
		t.Fatal(err)
	}
	restarted := &Captures{host: c.host}
	defer restarted.Close()
	if retry := restarted.routeOne(t.Context(), root, id, now); retry != 0 {
		t.Fatalf("delivery didn't recover: %s", retry)
	}
	if err := writeRouteState(folder, routerState{Stage: "ready", Draft: &draft}); err != nil {
		t.Fatal(err)
	}
	if retry := restarted.routeOne(t.Context(), root, id, now); retry != 0 {
		t.Fatalf("replay after confirmation didn't settle: %s", retry)
	}
	files, err := os.ReadDir(plan.Folder)
	if err != nil || len(files) != 2 {
		t.Fatalf("expected a page and CSV once: %d %v", len(files), err)
	}
	data, err := os.ReadFile(filepath.Join(plan.Folder, "Proof.csv"))
	if err != nil {
		t.Fatal(err)
	}
	rows, err := csv.NewReader(bytes.NewReader(data)).ReadAll()
	if err != nil || len(rows) != 2 || rows[1][1] != id {
		t.Fatalf("wrong delivered rows: %v", rows)
	}
	path := filepath.Join(folder, "images", "page.jpg")
	kept, err := os.ReadFile(path)
	if err != nil || sha256.Sum256(kept) != sha256.Sum256(original) {
		t.Fatal("the original changed after delivery")
	}
	if err := expireRoutedPhoto(root, id, now.Add(capturePhotoRetention)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("the expired original is still present")
	}
	history, err := os.ReadFile(filepath.Join(root, "history.jsonl"))
	if err != nil || bytes.Count(history, []byte(`"step":"delivered"`)) != 1 || !bytes.Contains(history, []byte(`"step":"photo_dropped"`)) {
		t.Fatalf("unexpected capture audit: %v", err)
	}
}

func TestCaptureRouterFiftyWaitOfflineInArrivalOrder770(t *testing.T) {
	c := routerFixture(t)
	root := c.Root()
	destination := filepath.Join(t.TempDir(), "share")
	if err := os.Mkdir(destination, 0700); err != nil {
		t.Fatal(err)
	}
	unlock := lockRouteCSV(t, filepath.Join(destination, "Proof.csv"))
	ids := make([]string, 0, 50)
	for i := range 50 {
		id := capture.NewID()
		ids = append(ids, id)
		routerPhoto(t, root, id)
		routerDraft(t, c, id, destination)
		if err := c.EnqueueCapture(root, id); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if c.routeOne(t.Context(), root, id, time.Now()) == 0 {
				t.Fatal("a locked CSV didn't put the head of the queue into waiting")
			}
		}
	}
	unlock()
	offline := destination + "-offline"
	if err := os.Rename(destination, offline); err != nil {
		t.Fatal(err)
	}
	if retry := c.routeOne(t.Context(), root, ids[0], time.Now().Add(30*time.Second)); retry == 0 {
		t.Fatal("the head of the queue settled while the share was away")
	}
	if err := os.Rename(offline, destination); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Add(time.Minute)
	for _, want := range ids {
		got, offset, err := c.router.next(root)
		if err != nil || got != want {
			t.Fatalf("queue arrival order changed: offset %d, %v", offset, err)
		}
		if retry := c.routeOne(t.Context(), root, got, now); retry != 0 {
			t.Fatalf("capture at offset %d is still waiting: %s", offset, retry)
		}
		if err := WriteMetadata(filepath.Join(root, "router.cursor"), []byte(fmt.Sprint(offset+routerQueueEntry))); err != nil {
			t.Fatal(err)
		}
	}
	file, err := os.Open(filepath.Join(destination, "Proof.csv"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	reader := csv.NewReader(file)
	_, _ = reader.Read()
	for _, id := range ids {
		row, err := reader.Read()
		if err != nil || len(row) != 2 || row[1] != id {
			t.Fatalf("destination order changed: %v", err)
		}
	}
	if _, err := reader.Read(); err != io.EOF {
		t.Fatal("destination has more rows than expected")
	}
}

func TestCaptureRouterCanSendDuplicateAnyway770(t *testing.T) {
	c := routerFixture(t)
	root, id := c.Root(), capture.NewID()
	routerPhoto(t, root, id)
	draft := routerDraft(t, c, id, "")
	draft.Duplicate = routeDuplicateKey(draft.Skill, []string{draft.Main}, draft.Fields)
	now := time.Now()
	first := capture.NewID()
	if err := rememberRouteDuplicate(root, draft.Duplicate, first, now); err != nil {
		t.Fatal(err)
	}
	if previous, ok := routeDuplicate(root, draft.Duplicate); !ok || previous.ID != first {
		t.Fatal("duplicate lookup did not find the earlier capture")
	}
	folder := filepath.Join(root, id)
	state := routerState{Stage: "inbox", Draft: &draft, Issues: []routeIssue{{"duplicate", "Looks like the proof sent today."}}}
	if err := writeRouteState(folder, state); err != nil {
		t.Fatal(err)
	}
	if err := c.SendDuplicate(root, id, now); err != nil {
		t.Fatal(err)
	}
	if retry := c.routeOne(context.Background(), root, id, now); retry != 0 {
		t.Fatalf("approved duplicate didn't deliver: %s", retry)
	}
}
