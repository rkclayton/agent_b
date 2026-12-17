package tools

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/session"
)

func TestSearchContinuationPreservesOrderAndScope(t *testing.T) {
	root := t.TempDir()
	cfg := config.Defaults(root)
	cfg.Tools.Grep.MaxMatches = 2
	for _, name := range []string{"a/one.txt", "a.txt", "z.txt"} {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("hit one\nhit two\nhit three"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	item := &session.Session{ID: "fixture", Workspace: root}
	identity := NewFileIdentity(nil)
	tool := NewSearch(identity.Wrap(NewGrep(cfg.Tools.Grep, cfg.Tools.ListDir)), identity.Wrap(NewGlob(cfg.Tools.FindFiles)))
	args := map[string]any{"pattern": "^hit", "target": "content"}
	var got []string
	for page := range 6 {
		detail := tool.CallDetailed(t.Context(), item, args)
		if detail.Err != nil {
			t.Fatalf("page %d: %+v", page, detail)
		}
		_, body, _ := strings.Cut(detail.Content, "\n")
		got = append(got, strings.Split(body, "\n")...)
		cursor, _ := detail.Metadata["cursor"].(string)
		if cursor == "" {
			if detail.Metadata["search_status"] != "complete" {
				t.Fatalf("final page: %+v", detail)
			}
			break
		}
		args["cursor"] = cursor
		if page == 0 {
			other := &session.Session{ID: "other", Workspace: root}
			if detail := tool.CallDetailed(t.Context(), other, args); detail.Err == nil {
				t.Fatal("cursor was reusable by another chat")
			}
			if _, err := tool.CallAsOperator(t.Context(), item, args); err == nil {
				t.Fatal("cursor was reusable across identity routes")
			}
		}
	}
	if len(got) != 9 || got[0] != "a/one.txt:1: hit one" || got[2] != "a/one.txt:3: hit three" || got[3] != "a.txt:1: hit one" || got[8] != "z.txt:3: hit three" {
		t.Fatalf("paths or lines skipped or repeated: %v", got)
	}
	args = map[string]any{"pattern": "^hit", "target": "content"}
	detail := tool.CallDetailed(t.Context(), item, args)
	args["cursor"] = detail.Metadata["cursor"]
	if err := os.WriteFile(filepath.Join(root, "a", "one.txt"), []byte("hit changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	if detail := tool.CallDetailed(t.Context(), item, args); detail.Err == nil {
		t.Fatal("changed cursor file accepted")
	}
}

func TestSearchSingleFileReturnsContextAroundMatches3a4(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "fixture.txt")
	if err := os.WriteFile(file, []byte("one\ntwo\nneedle\nfour\nfive\nsix\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Defaults(root)
	tool := NewSearch(NewGrep(cfg.Tools.Grep, cfg.Tools.ListDir), NewGlob(cfg.Tools.FindFiles))
	detail := tool.CallDetailed(t.Context(), &session.Session{Workspace: root}, map[string]any{
		"path": "fixture.txt", "pattern": "needle", "context_lines": 2,
	})
	want := strings.Join([]string{"fixture.txt:1- one", "fixture.txt:2- two", "fixture.txt:3: needle",
		"fixture.txt:4- four", "fixture.txt:5- five"}, "\n")
	if detail.Err != nil || !strings.HasSuffix(detail.Content, want) || detail.Metadata["matches"] != 1 {
		t.Fatalf("single-file context: %+v", detail)
	}
}

func TestSearchNamePaginationAtResultBound(t *testing.T) {
	root := t.TempDir()
	cfg := config.Defaults(root)
	item := &session.Session{ID: "fixture", Workspace: root}
	tool := NewSearch(nil, NewGlob(cfg.Tools.FindFiles))
	for index := range globMaxResults + 1 {
		writeGlobFixture(t, root, fmt.Sprintf("file-%03d.txt", index))
		detail := CallDetail{}
		if index >= globMaxResults-2 {
			detail = tool.CallDetailed(t.Context(), item, map[string]any{"target": "name", "pattern": "*.txt"})
		}
		if index == globMaxResults-2 || index == globMaxResults-1 {
			if detail.Metadata["search_status"] != "complete" || detail.Metadata["matches"] != index+1 {
				t.Fatalf("size %d: %+v", index+1, detail)
			}
		}
		if index == globMaxResults {
			if detail.Metadata["search_status"] != "limit reached" || detail.Metadata["matches"] != globMaxResults {
				t.Fatalf("over limit: %+v", detail)
			}
			next := tool.CallDetailed(t.Context(), item, map[string]any{"target": "name", "pattern": "*.txt", "cursor": detail.Metadata["cursor"]})
			if next.Metadata["matches"] != 1 || !strings.HasSuffix(next.Content, "file-200.txt") {
				t.Fatalf("resumed: %+v", next)
			}
		}
	}
}

func TestSearchOuterDeadlineKeepsCompletedHits(t *testing.T) {
	root := t.TempDir()
	writeGlobFixture(t, root, "hit.txt")
	cfg := config.Defaults(root)
	item := &session.Session{ID: "fixture", Workspace: root}
	for _, hit := range []bool{false, true} {
		release := make(chan struct{})
		glob := NewGlobWithDeadline(cfg.Tools.FindFiles, time.Minute, func(_ context.Context, root string, visit fs.WalkDirFunc) error {
			if hit {
				path := filepath.Join(root, "hit.txt")
				info, err := os.Stat(path)
				if err != nil {
					return err
				}
				if err := visit(path, fs.FileInfoToDirEntry(info), nil); err != nil {
					return err
				}
			}
			<-release
			return nil
		})
		tool := NewSearch(nil, glob)
		tool.timeout = 100 * time.Millisecond
		result := tool.CallDetailed(t.Context(), item, map[string]any{"pattern": "*.txt", "target": "name"})
		close(release)
		if result.Metadata["search_status"] != "timed out" || result.Metadata["partial"] != true || strings.Contains(result.Content, "hit.txt") != hit {
			t.Fatalf("hit=%t: %+v", hit, result)
		}
	}
}

func TestSearchCursorCacheAtCapacity(t *testing.T) {
	tool := NewSearch(nil, nil)
	start := time.Now()
	tool.saveCursor(searchCursor{path: "first.txt"})
	for index := range 128 {
		tool.saveCursor(searchCursor{path: fmt.Sprintf("page-%d.txt", index)})
	}
	if len(tool.cursors) != 128 {
		t.Fatalf("unexpected cache contents at %d entries", len(tool.cursors))
	}
	t.Logf("stored and evicted one cursor at the 128-entry cap in %s", time.Since(start))
}
