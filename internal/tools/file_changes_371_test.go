package tools

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLargeSourceEditReceipt371(t *testing.T) {
	root := t.TempDir()
	chat := testSession(root, "fixture", "Fixture")
	editor, writer, _, _ := testTools(root)
	for _, size := range []int{63 << 10, 98 << 10, 3 << 20} {
		prefix := strings.Repeat("// context\r\n", size/12)
		source := prefix + "val count = 1\r\n"
		path := filepath.Join(root, "Fixture.kt")
		if err := os.WriteFile(path, []byte(source), 0600); err != nil {
			t.Fatal(err)
		}
		for i, tool := range []Tool{editor, writer} {
			args := map[string]any{"path": "Fixture.kt", "old_string": "val count = 1", "new_string": "val count = 2"}
			old, new := "val count = 1", "val count = 2"
			if i == 1 {
				old, new = "val count = 2", "val count = 3"
				args = map[string]any{"path": "Fixture.kt", "content": prefix + new + "\r\n"}
			}
			ctx, changes := WithFileChanges(t.Context())
			if _, err := tool.Call(ctx, chat, args); err != nil {
				t.Fatal(err)
			}
			got := changes()
			at := strings.Count(prefix, "\n") - 2
			header := fmt.Sprintf("@@ -%d,4 +%d,4 @@", at, at)
			if len(got) != 1 || !strings.Contains(got[0].Diff, header) {
				t.Fatalf("missing %s in receipt", header)
			}
			raw, err := json.Marshal(got)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("%s input=%d receipt=%d", tool.Name(), len(source), len(raw))

			if len(got) != 1 || got[0].Added != 1 || got[0].Removed != 1 || !strings.Contains(got[0].Diff, "-"+old+"\r\n+"+new) || len(got[0].Diff) > changeTextBytes {
				t.Fatalf("%d-byte %s: %+v", len(source), tool.Name(), got)
			}
		}
	}
}

func TestEditCrossingCaptureBoundary371(t *testing.T) {
	prefix := strings.Repeat("line\n", 13106)
	old := "abcdef-before"
	before := writtenFileVersion([]byte(prefix + old + "\nlast\n"))
	after := writtenFileVersion([]byte(prefix + "abcdef-after\nlast\n"))
	change := recordedFileChange("file.txt", before, after)
	if change.Added != 1 || change.Removed != 1 || !strings.Contains(change.Diff, "-abcdef-before\n+abcdef-after") {
		t.Fatal(change)
	}
	r := &fileChanges{}
	r.recordWrite("file.txt", before, []byte("stale baseline"), true, after)
	if len(r.items) != 1 || r.items[0].Diff != "" || r.items[0].Status != "unavailable" {
		t.Fatal(r.items)
	}
}
