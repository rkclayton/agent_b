package chatstore

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestConcurrentMetadataReadWrite2z6(t *testing.T) {
	store := New(t.TempDir())
	paths := make([]string, 50)
	for i := range paths {
		var err error
		paths[i], err = store.Create(fmt.Sprint(i), "fixture", time.Now())
		if err != nil {
			t.Fatal(err)
		}
	}
	started := time.Now()
	var workers sync.WaitGroup
	for worker := 0; worker < 8; worker++ {
		workers.Add(1)
		go func(writer bool) {
			defer workers.Done()
			for i := 0; i < 200; i++ {
				path := paths[i%len(paths)]
				metadata, err := ReadMetadata(path)
				if err == nil && writer {
					metadata.Pinned = true
					err = WriteMetadata(path, metadata)
				}
				if err != nil {
					t.Errorf("concurrent metadata operation: %v", err)
					return
				}
			}
		}(worker%2 == 0)
	}
	workers.Wait()
	t.Logf("50 chats, 1600 reads and 800 writes: %s", time.Since(started))
}

func TestWatchRescansExplorerMoveByIdentity(t *testing.T) {
	store := New(filepath.Join(t.TempDir(), "chats"))
	path, err := store.Create("stable", "Before", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	changes := make(chan []Entry, 4)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = store.Watch(ctx, func(entries []Entry) { changes <- entries }) }()
	select {
	case <-changes:
	case <-time.After(2 * time.Second):
		t.Fatal("initial scan timed out")
	}
	folder := filepath.Join(store.Root(), "Moved")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(folder, "After")
	if err := os.Rename(path, moved); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(2 * time.Second)
	for {
		select {
		case entries := <-changes:
			for _, entry := range entries {
				if entry.Metadata.ID == "stable" && entry.Path == moved {
					return
				}
			}
		case <-deadline:
			t.Fatal("move was not rescanned by identity")
		}
	}
}

func TestWatchCoalescesBurstAndStillNoticesOneChange(t *testing.T) {
	store := New(filepath.Join(t.TempDir(), "chats"))
	var files []string
	for index := 0; index < 45; index++ {
		path, err := store.Create(fmt.Sprintf("burst-%02d", index), fmt.Sprintf("Burst %02d", index), time.Now())
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, filepath.Join(path, "chat.json"))
	}
	changes := make(chan []Entry, 64)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = store.Watch(ctx, func(entries []Entry) { changes <- entries }) }()
	select {
	case entries := <-changes:
		if len(entries) != 45 {
			t.Fatalf("initial scan saw %d chats, want 45", len(entries))
		}
	// The first cold read of this 45-file tree measured up to 2.11 s before
	// load; ten seconds is the same established cold-scan bound used below.
	case <-time.After(10 * time.Second):
		t.Fatal("initial scan timed out")
	}
	for index, path := range files {
		stamp := time.Now().Add(time.Duration(index+1) * time.Second)
		if err := os.Chtimes(path, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	// Item 2wk: this waits for the coalesced rescan, not a latency. The rescan's first read of 45
	// just-written chat.json files measured 0.58–2.11 s (a second read of the same files 4–8 ms:
	// the machine's first-open cost of new files), and the rescan arrived 0.98–1.69 s after the
	// burst alone and 1.41–1.59 s under the apart suite's load, so a 2 s wait failed on the machine.
	burst := time.Now()
	deadline := time.After(10 * time.Second)
	rescans := 0
	for {
		select {
		case entries := <-changes:
			rescans++
			if len(entries) != 45 {
				t.Fatalf("burst rescan saw %d chats, want 45", len(entries))
			}
			t.Logf("burst arrived after %v in %d rescan(s)", time.Since(burst), rescans)
			// Hosted Windows needed 0.98 s to create the old fixture, so the
			// 250 ms debounce fired three times and the first scan saw 3 chats.
			// These files already exist: this is a real event burst, and after
			// its complete scan the watcher must settle for one quiet window.
			select {
			case <-changes:
				continue
			case <-time.After(500 * time.Millisecond):
			}
			if rescans >= len(files) {
				t.Fatalf("45 writes were not coalesced: %d rescans", rescans)
			}
			goto converged
		case <-deadline:
			t.Fatal("burst scan timed out")
		}
	}
converged:
	if err := os.Chtimes(files[0], time.Now(), time.Now()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-changes:
	case <-time.After(2 * time.Second):
		t.Fatal("one changed file was not noticed within the existing two-second bound")
	}
}

func TestCreateWritesChatMetadataInNamedDirectory(t *testing.T) {
	root := filepath.Join(t.TempDir(), "chats")
	created := time.Date(2026, 9, 29, 21, 17, 0, 0, time.UTC)
	store := New(root)
	first, err := store.Create("s2", "Build: report?", created)
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.Create("s3", "Build: report?", created.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if first != filepath.Join(root, "Build-report") || second != filepath.Join(root, "Build-report-2") {
		t.Fatalf("paths = %q, %q", first, second)
	}
	metadata, err := ReadMetadata(first)
	if err != nil {
		t.Fatal(err)
	}
	if metadata.ID != "s2" || metadata.Label != "Build: report?" || !metadata.Created.Equal(created) {
		t.Fatalf("metadata = %+v", metadata)
	}
	if info, err := os.Stat(filepath.Join(first, "chat.json")); err != nil || info.IsDir() {
		t.Fatalf("chat.json: %v, %+v", err, info)
	}
}

func TestFindUsesChatJSONIdentityRatherThanDirectoryName(t *testing.T) {
	store := New(filepath.Join(t.TempDir(), "chats"))
	path, err := store.Create("stable-id", "Before", time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(store.Root(), "Folder", "After")
	if err := os.MkdirAll(filepath.Dir(moved), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path, moved); err != nil {
		t.Fatal(err)
	}
	entry, found, err := store.Find("stable-id")
	if err != nil || !found || entry.Path != moved || entry.Metadata.ID != "stable-id" {
		t.Fatalf("Find = %+v, %v, %v", entry, found, err)
	}
}

func TestMigrateMovesLegacyBytesOnceAndWritesIdentity(t *testing.T) {
	root := t.TempDir()
	legacy := filepath.Join(root, "scratch", "s7")
	if err := os.MkdirAll(filepath.Join(legacy, "nested"), 0o700); err != nil {
		t.Fatal(err)
	}
	original := []byte("byte-for-byte migration proof\x00\xff")
	file := filepath.Join(legacy, "nested", "proof.bin")
	if err := os.WriteFile(file, original, 0o600); err != nil {
		t.Fatal(err)
	}
	wantHash := sha256.Sum256(original)
	created := time.Date(2026, 9, 29, 21, 17, 0, 0, time.UTC)
	store := New(filepath.Join(root, "chats"))
	destination, migrated, err := store.Migrate(legacy, "s7", "Existing chat", created)
	if err != nil || !migrated {
		t.Fatalf("Migrate = %q, %v, %v", destination, migrated, err)
	}
	if _, err := os.Stat(legacy); !os.IsNotExist(err) {
		t.Fatalf("legacy remains: %v", err)
	}
	moved, err := os.ReadFile(filepath.Join(destination, "nested", "proof.bin"))
	if err != nil || sha256.Sum256(moved) != wantHash {
		t.Fatalf("moved bytes changed: %v", err)
	}
	metadata, err := ReadMetadata(destination)
	if err != nil || metadata.ID != "s7" || metadata.Label != "Existing chat" || !metadata.Created.Equal(created) {
		t.Fatalf("metadata = %+v, %v", metadata, err)
	}
	again, migrated, err := store.Migrate(legacy, "s7", "Existing chat", created)
	if err != nil || migrated || again != destination {
		t.Fatalf("second Migrate = %q, %v, %v", again, migrated, err)
	}
}

func TestRestoreChoosesTheOldestDuplicateChatIdentity2sc(t *testing.T) {
	root := t.TempDir()
	store := New(filepath.Join(root, "chats"))
	older := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	first, err := store.Create("same", "first", older)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.Create("same", "second", older.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	path, migrated, err := store.Migrate(filepath.Join(root, "missing"), "same", "ignored", older)
	if err != nil || migrated || path != first {
		t.Fatalf("path=%q first=%q migrated=%v err=%v", path, first, migrated, err)
	}
}

func TestCleanupPreservesUnmarkedOrphansAndRemovesAppOwnedDuplicates(t *testing.T) {
	store := New(filepath.Join(t.TempDir(), "chats"))
	now := time.Date(2026, 10, 11, 0, 0, 0, 0, time.UTC)
	makeChat := func(id, label string, created time.Time) string {
		t.Helper()
		path, err := store.Create(id, label, created)
		if err != nil {
			t.Fatal(err)
		}
		return path
	}
	onlyMetadata := makeChat("empty", "empty", now)
	appOwned := makeChat("app", "app", now)
	if err := os.MkdirAll(filepath.Join(appOwned, "attachments", ".agentb-index"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appOwned, "attachments", "upload.txt"), []byte("upload"), 0o600); err != nil {
		t.Fatal(err)
	}
	unknown := makeChat("held", "held", now)
	unknownFile := filepath.Join(unknown, "work.txt")
	if err := os.WriteFile(unknownFile, []byte("exact bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	canonical := makeChat("same", "first", now.Add(-time.Hour))
	spare := makeChat("same", "second", now)
	archived := makeChat("archived", "kept name", now)
	meta, _ := ReadMetadata(archived)
	meta.ArchivedAt = now
	meta.Pinned = true
	if err := WriteMetadata(archived, meta); err != nil {
		t.Fatal(err)
	}
	unmarked := makeChat("ordinary", "ordinary", now)
	unmarkedBytes, _ := os.ReadFile(filepath.Join(unmarked, MetadataFile))
	markedEmpty := makeChat("marked-empty", "marked-empty", now)
	meta, _ = ReadMetadata(markedEmpty)
	meta.ArchivedAt = now
	if err := WriteMetadata(markedEmpty, meta); err != nil {
		t.Fatal(err)
	}

	result, err := store.Cleanup(map[string]bool{"same": true, "archived": true, "ordinary": true})
	if err != nil {
		t.Fatal(err)
	}
	if result.Removed != 1 || len(result.Kept) != 4 {
		t.Fatalf("cleanup = %+v", result)
	}
	if _, err := os.Stat(spare); !os.IsNotExist(err) {
		t.Fatalf("duplicate remains at %s: %v", spare, err)
	}
	for _, path := range []string{canonical, archived, unmarked, unknown, onlyMetadata, appOwned, markedEmpty} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("kept path %s: %v", path, err)
		}
	}
	if got, _ := os.ReadFile(unknownFile); string(got) != "exact bytes" {
		t.Fatalf("unknown bytes = %q", got)
	}
	if got, _ := os.ReadFile(filepath.Join(unmarked, MetadataFile)); string(got) != string(unmarkedBytes) {
		t.Fatal("unmarked metadata changed")
	}
	meta, err = ReadMetadata(archived)
	if err != nil || meta.ArchivedAt.IsZero() || !meta.Pinned || meta.Label != "kept name" {
		t.Fatalf("restored metadata = %+v, %v", meta, err)
	}
}

func TestPinSurvivesRestartAndMove2qz(t *testing.T) {
	root := t.TempDir()
	store := New(root)
	if _, err := store.Create("pinned", "Pinned", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := store.SetPinned("pinned", true); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddFolder("", "Work"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Move("pinned", "Work"); err != nil {
		t.Fatal(err)
	}
	entry, found, err := New(root).Find("pinned")
	if err != nil || !found || !entry.Metadata.Pinned {
		t.Fatalf("restart after move: found=%v metadata=%+v err=%v", found, entry.Metadata, err)
	}
}

func TestSetArchivedPersistsAndCleanupKeepsIt2xt(t *testing.T) {
	root := t.TempDir()
	store := New(root)
	path, err := store.Create("archived", "Archived", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err = store.SetArchived("archived", true); err != nil {
		t.Fatal(err)
	}
	metadata, err := ReadMetadata(path)
	if err != nil || metadata.ArchivedAt.IsZero() {
		t.Fatalf("archived metadata = %+v, %v", metadata, err)
	}
	if _, err = store.Cleanup(map[string]bool{"archived": true}); err != nil {
		t.Fatal(err)
	}
	metadata, err = ReadMetadata(path)
	if err != nil || metadata.ArchivedAt.IsZero() {
		t.Fatalf("cleanup cleared archive = %+v, %v", metadata, err)
	}
	if err = store.SetArchived("archived", false); err != nil {
		t.Fatal(err)
	}
	metadata, err = ReadMetadata(path)
	if err != nil || !metadata.ArchivedAt.IsZero() {
		t.Fatalf("restored metadata = %+v, %v", metadata, err)
	}
}

func TestOldChatIsNeverMarkedArchived2ta(t *testing.T) {
	store := New(filepath.Join(t.TempDir(), "chats"))
	now := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	for _, item := range []struct {
		id   string
		age  int
		live bool
	}{{"old", 15, false}, {"recent", 13, false}, {"live", 15, true}} {
		path, err := store.Create(item.id, item.id, now.AddDate(0, 0, -item.age))
		if err != nil {
			t.Fatal(err)
		}
		meta, err := ReadMetadata(path)
		if err != nil {
			t.Fatal(err)
		}
		meta.LastActivity = now.AddDate(0, 0, -item.age)
		meta.Live = item.live
		if err := WriteMetadata(path, meta); err != nil {
			t.Fatal(err)
		}
	}
	for _, entry := range mustScan(t, store) {
		if !entry.Metadata.ArchivedAt.IsZero() {
			t.Fatalf("chat %s was archived", entry.Metadata.ID)
		}
	}
}

func TestArchiveCreatesOnlyMetadataForAnExternalChat3ab(t *testing.T) {
	root := t.TempDir()
	store := New(root)
	created := time.Now().UTC().Truncate(time.Second)
	path, err := store.SetArchivedPath("external", true, Metadata{ID: "external", Label: "Fixture work chat", Created: created})
	if err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(path)
	if err != nil || len(entries) != 1 || entries[0].Name() != MetadataFile {
		t.Fatalf("external chat home: entries=%v err=%v", entries, err)
	}
	restarted := New(root)
	entry, found, err := restarted.Find("external")
	if err != nil || !found || !entry.Metadata.Created.Equal(created) || entry.Metadata.ArchivedAt.IsZero() {
		t.Fatalf("retained archive: entry=%+v found=%t err=%v", entry, found, err)
	}
	if err := restarted.SetArchived("external", false); err != nil {
		t.Fatal(err)
	}
	entry, found, err = restarted.Find("external")
	if err != nil || !found || !entry.Metadata.ArchivedAt.IsZero() {
		t.Fatalf("unarchive: entry=%+v found=%t err=%v", entry, found, err)
	}
}

func mustScan(t *testing.T, store *Store) []Entry {
	t.Helper()
	entries, err := store.Scan()
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

func TestNoticeModeAndLastUserMessageSurviveMoveAndRestart2re(t *testing.T) {
	root := t.TempDir()
	store := New(root)
	if _, err := store.Create("chat", "one", time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddFolder("", "Work"); err != nil {
		t.Fatal(err)
	}
	when := time.Date(2026, 10, 13, 12, 0, 0, 0, time.UTC)
	if err := store.SetNotice("chat", "off", when); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Move("chat", "Work"); err != nil {
		t.Fatal(err)
	}
	states, err := New(root).NoticeStates()
	if err != nil || states["chat"].Notify != "off" || !states["chat"].LastUserMessage.Equal(when) {
		t.Fatalf("states=%+v err=%v", states, err)
	}
}

func TestMoveRetriesATransientWindowsSharingDenial2vp(t *testing.T) {
	attempts := 0
	err := renameChat("source", "destination", func(_, _ string) error {
		attempts++
		if attempts < 3 {
			return &os.PathError{Op: "rename", Path: "source", Err: os.ErrPermission}
		}
		return nil
	})
	if err != nil || attempts != 3 {
		t.Fatalf("err=%v attempts=%d", err, attempts)
	}
}

func TestAppOwnedFolderKeepsPersonalFolders(t *testing.T) {
	for relative, owned := range map[string]bool{
		"tool-results": true, "tool-results/s69": true, "Work/.agentb-tool-results": true,
		"Work/.agentb-tool-results/v2": true, ".agentb-tool-results": true,
		"Work": false, "Projects/tool-results": false, "tool-results notes": false, "my-tool-results": false,
	} {
		if got := AppOwnedFolder(relative); got != owned {
			t.Errorf("AppOwnedFolder(%q)=%v, want %v", relative, got, owned)
		}
	}
}

func TestWatchIgnoresOrdinaryFileWrites36t(t *testing.T) {
	store := New(t.TempDir())
	chat, err := store.Create("main", "Fixture", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	changes := make(chan []Entry, 4)
	go func() { _ = store.Watch(ctx, func(rows []Entry) { changes <- rows }) }()
	select {
	case <-changes:
	case <-time.After(10 * time.Second):
		t.Fatal("initial tree missing")
	}
	if err := os.WriteFile(filepath.Join(chat, "log.txt"), []byte("working"), 0600); err != nil {
		t.Fatal(err)
	}
	select {
	case <-changes:
		t.Fatal("unrelated write rescanned chats")
	case <-time.After(time.Second):
	}
}
