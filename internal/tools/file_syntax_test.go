package tools

import (
	"context"
	"os"
	"strings"
	"testing"
)

func TestFileToolsReportInterpreterSyntaxWithoutRunningCode35g(t *testing.T) {
	for _, tc := range []struct {
		path, language, valid, invalid, line string
	}{
		{"fixture.py", "python", "# fixture\nraise RuntimeError('must stay unexecuted')\n", "# fixture\nprint(]\n", "line 2:"},
		{"fixture.js", "javascript", "// fixture\nthrow new Error('must stay unexecuted');\n", "// fixture\nconst value = ;\n", "fixture.js:2"},
		{"fixture.mjs", "javascript", "// fixture\nexport const value = 1;\n", "// fixture\nexport const value = ;\n", "fixture.mjs:2"},
		{"fixture.ps1", "powershell", "# fixture\nthrow 'must stay unexecuted'\n", "# fixture\n$value = )\n", "line 2:"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			root := t.TempDir()
			editFile, writeFile, _, _ := testTools(root)
			chat := testSession(root, "a", "A")
			saved, err := writeFile.Call(context.Background(), chat, map[string]any{"path": tc.path, "content": tc.valid})
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(saved, "interpreter unavailable") {
				t.Skipf("%s interpreter unavailable: %s", tc.language, saved)
			}
			passed := "syntax check: passed (" + tc.language + ")"
			failed := "syntax check: failed (" + tc.language + ")"
			if !strings.Contains(saved, passed) {
				t.Fatalf("write result %q lacks %q", saved, passed)
			}
			broken, err := edit(t, editFile, chat, tc.path, tc.valid, tc.invalid)
			if err != nil || !strings.Contains(broken, failed) || !strings.Contains(broken, tc.line) {
				t.Fatalf("broken edit result = %q, %v, want %q and %q", broken, err, failed, tc.line)
			}
			data, err := os.ReadFile(root + string(os.PathSeparator) + tc.path)
			if err != nil || string(data) != tc.invalid {
				t.Fatalf("failed syntax check changed the committed edit: %q, %v", data, err)
			}
			fixed, err := edit(t, editFile, chat, tc.path, tc.invalid, tc.valid)
			if err != nil || !strings.Contains(fixed, passed) {
				t.Fatalf("fixed edit result = %q, %v, want %q", fixed, err, passed)
			}
			written, err := writeFile.Call(context.Background(), chat, map[string]any{"path": tc.path, "content": tc.invalid})
			if err != nil || !strings.Contains(written, failed) || !strings.Contains(written, tc.line) {
				t.Fatalf("broken write result = %q, %v, want %q and %q", written, err, failed, tc.line)
			}
		})
	}
}

func TestFileEditExplicitlyReportsUncheckedText35g(t *testing.T) {
	root := t.TempDir()
	editFile, _, _, _ := testTools(root)
	writeFixture(t, root, "fixture.txt", []byte("before\n"))
	result, err := edit(t, editFile, testSession(root, "a", "A"), "fixture.txt", "before", "after")
	if err != nil || !strings.HasSuffix(result, "syntax check: none for .txt") {
		t.Fatalf("unchecked edit result = %q, %v", result, err)
	}
}
