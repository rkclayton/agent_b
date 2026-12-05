package events

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRetainedResultQuotaExpiryAndRestart33w(t *testing.T) {
	root := t.TempDir()
	now := time.Now().Round(time.Second)
	open := func() *RetainedResults {
		store := NewRetainedResults(root)
		store.now = func() time.Time { return now }
		store.resultMax, store.chatMax, store.totalMax = 8, 12, 16
		return store
	}
	store := open()
	first, err := store.Save("profile-one", "s1", "12345678")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Save("profile-one", "s1", "12345678901234567"); err == nil || !strings.Contains(err.Error(), "per-result") {
		t.Fatalf("oversized result: %v", err)
	}
	if _, err := store.Save("profile-one", "s1", "abcde"); err == nil || !strings.Contains(err.Error(), "chat quota") {
		t.Fatalf("per-chat quota: %v", err)
	}
	now = now.Add(time.Second * 3)
	second, err := store.Save("profile-two", "s1", "abcdefgh")
	if err != nil {
		t.Fatal(err)
	}
	digest, _, _ := strings.Cut(second, "/")
	if err := os.Chtimes(filepath.Join(store.chatDirectory("profile-two", "s1"), digest+".spill"), now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Save("profile-one", "s2", "new"); err == nil || !strings.Contains(err.Error(), "installation quota") {
		t.Fatalf("installation quota: %v", err)
	}
	if _, err := store.Read("profile-two", "s1", first); !errors.Is(err, ErrRetainedUnavailable) {
		t.Fatalf("cross-profile result: %v", err)
	}
	dir := store.chatDirectory("profile-one", "s1")
	pending := filepath.Join(dir, ".pending-12345678")
	independent := filepath.Join(dir, "user-notes.txt")
	for _, path := range []string{pending, independent} {
		if err := os.WriteFile(path, []byte("fixture"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	store = open()
	usage, err := store.Usage()
	if err != nil || usage.Bytes != 16 {
		t.Fatalf("reconstructed quota: %+v %v", usage, err)
	}
	if _, err := os.Stat(pending); !os.IsNotExist(err) {
		t.Fatalf("abandoned stage survived: %v", err)
	}
	if got, err := store.Read("profile-one", "s1", first); err != nil || string(got[3:]) != "45678" {
		t.Fatalf("resumed bytes: %q %v", got, err)
	}
	now = now.Add(RetainedResultAge - time.Second)
	replacement, err := store.Save("profile-one", "s2", "12345678")
	if err != nil || replacement == first {
		t.Fatalf("quota reuse: %q %v", replacement, err)
	}
	if _, err := store.Read("profile-one", "s1", first); !errors.Is(err, ErrRetainedUnavailable) {
		t.Fatalf("expired identity: %v", err)
	}
	var reads sync.WaitGroup
	reads.Add(4)
	for range 4 {
		go func() {
			defer reads.Done()
			if got, err := store.Read("profile-two", "s1", second); err != nil || string(got) != "abcdefgh" {
				t.Errorf("concurrent retained read: %q %v", got, err)
			}
		}()
	}
	for range 2 {
		if err := store.DeleteChat("profile-one", "s2"); err != nil {
			t.Error(err)
		}
	}
	reads.Wait()
	if got, err := store.Read("profile-two", "s1", second); err != nil || string(got) != "abcdefgh" {
		t.Fatalf("other chat after cleanup and retry: %q %v", got, err)
	}
	if got, err := os.ReadFile(independent); err != nil || string(got) != "fixture" {
		t.Fatalf("independent file after cleanup: %q %v", got, err)
	}
}

func TestRetainedResultOrphanUsesDurableChatAndPendingFlightOnly33w(t *testing.T) {
	root := t.TempDir()
	profile := filepath.Join(root, "chats")
	if err := os.Mkdir(profile, 0o700); err != nil {
		t.Fatal(err)
	}
	store := NewRetainedResults(root)
	ids := make(map[string]string)
	for _, chat := range []string{"s1", "s2", "s3"} {
		id, err := store.Save(profile, chat, "fixture")
		if err != nil {
			t.Fatal(err)
		}
		ids[chat] = id
	}
	for _, path := range []string{filepath.Join(profile, "s1.jsonl"), PendingChatPath(profile, "s2"), filepath.Join(profile, "s3-test.jsonl")} {
		if err := os.WriteFile(path, []byte("fixture"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	store = NewRetainedResults(root)
	for range 2 {
		if err := store.ReclaimUnjournaled(profile); err != nil {
			t.Fatal(err)
		}
	}
	for _, chat := range []string{"s1", "s2"} {
		if got, err := store.Read(profile, chat, ids[chat]); err != nil || string(got) != "fixture" {
			t.Fatalf("owned result for %s: %q %v", chat, got, err)
		}
	}
	if _, err := store.Read(profile, "s3", ids["s3"]); !errors.Is(err, ErrRetainedUnavailable) {
		t.Fatalf("orphan retained: %v", err)
	}
	if _, err := os.Stat(filepath.Join(profile, "s3-test.jsonl")); err != nil {
		t.Fatal(err)
	}
}
