package tools

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"harness/internal/session"
)

// Item 2ep: Markdown with two ## sections and tables becomes a two-sheet
// workbook; numbers are numbers, and text a model wrote that starts with `=`
// or carries XML stays inert text.
func TestMarkdownBecomesAWorkbookWithInertCells(t *testing.T) {
	markdown := "# Report\n\n## Tasks\n\n| Order | Step |\n| --- | --- |\n| 1 | Map <printers> & queues |\n| 2 | =HYPERLINK(\"http://example.invalid\") |\n\n## Notes | extra\n\n| Note |\n|:--|\n| pipe \\| kept |\n"
	sheets, err := markdownWorkbook(markdown)
	if err != nil {
		t.Fatal(err)
	}
	if len(sheets) != 2 || sheets[0].name != "Tasks" || len(sheets[0].rows) != 3 || sheets[1].rows[1][0] != "pipe | kept" {
		t.Fatalf("sheets=%+v", sheets)
	}
	workbook, err := buildWorkbook(sheets)
	if err != nil {
		t.Fatal(err)
	}
	reader, err := zip.NewReader(bytes.NewReader(workbook), int64(len(workbook)))
	if err != nil {
		t.Fatal(err)
	}
	parts := map[string]string{}
	for _, file := range reader.File {
		opened, _ := file.Open()
		data, _ := io.ReadAll(opened)
		opened.Close()
		parts[file.Name] = string(data)
	}
	for _, name := range []string{"[Content_Types].xml", "_rels/.rels", "xl/workbook.xml", "xl/_rels/workbook.xml.rels", "xl/styles.xml", "xl/worksheets/sheet1.xml", "xl/worksheets/sheet2.xml"} {
		if parts[name] == "" {
			t.Fatalf("workbook lacks %s", name)
		}
	}
	sheet := parts["xl/worksheets/sheet1.xml"]
	for _, want := range []string{`<c r="A2"><v>1</v></c>`, `Map &lt;printers&gt; &amp; queues`, `t="inlineStr"><is><t xml:space="preserve">=HYPERLINK(&quot;http://example.invalid&quot;)</t>`} {
		if !strings.Contains(sheet, want) {
			t.Fatalf("sheet1 lacks %q:\n%s", want, sheet)
		}
	}
	if strings.Contains(sheet, "<f>") {
		t.Fatal("a formula element was written")
	}
	if !strings.Contains(parts["xl/workbook.xml"], `name="Notes  extra"`) && !strings.Contains(parts["xl/workbook.xml"], `name="Notes | extra"`) {
		t.Fatalf("sheet names: %s", parts["xl/workbook.xml"])
	}
}

func TestMarkdownWithoutATableIsRefusedWithTheReason(t *testing.T) {
	if _, err := markdownWorkbook("## Empty\n\nno table here\n"); err == nil || !strings.Contains(err.Error(), "no Markdown table") {
		t.Fatalf("err=%v", err)
	}
	if _, err := markdownWorkbook("just prose"); err == nil {
		t.Fatal("prose with no table must be refused")
	}
}

func TestSheetNamesAreValidAndUnique(t *testing.T) {
	used := map[string]bool{}
	first := uniqueSheetName("Q1: [draft]/*?", 1, used)
	second := uniqueSheetName("Q1 draft", 2, used)
	long := uniqueSheetName(strings.Repeat("x", 40), 3, used)
	if strings.ContainsAny(first, `[]:*?/\`) || len([]rune(long)) > 31 || second == "" {
		t.Fatalf("first=%q second=%q long=%q", first, second, long)
	}
}

func TestWriteWorkbookKeepsAllTables35f(t *testing.T) {
	const first = "| Name | Count |\n| --- | --- |\n| Oak | 3 |\n| Ash | 6 |\n"
	const second = "Name | Count\n--- | ---\nElm | 4\n"
	cases := []struct {
		name, markdown string
		sheets         []string
	}{
		{"two level-one headings", "# Grove\n\n" + first + "# Reserve\n\n" + second, []string{"Grove", "Reserve"}},
		{"two tables under a heading", "###### Grove\n" + first + "\n" + second, []string{"Grove", "Sheet1"}},
		{"two tables without headings", first + "\n" + second, []string{"Sheet1", "Sheet2"}},
		{"adjacent tables", first + second, []string{"Sheet1", "Sheet2"}},
		{"default skips a later explicit name", first + "\n### Sheet1\n" + second, []string{"Sheet2", "Sheet1"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			tool := NewWriteFile(NewFileCoordinator(session.NewWorkspaceRegistry(), nil, nil))
			result, err := tool.Call(context.Background(), &session.Session{Workspace: root}, map[string]any{
				"path": "grove.xlsx", "content": tc.markdown,
			})
			if err != nil {
				t.Fatal(err)
			}
			wantSummary := tc.sheets[0] + " (3 rows), " + tc.sheets[1] + " (2 rows)"
			if !strings.Contains(result, wantSummary) {
				t.Fatalf("tool result %q lacks %q", result, wantSummary)
			}
			book, err := zip.OpenReader(filepath.Join(root, "grove.xlsx"))
			if err != nil {
				t.Fatal(err)
			}
			defer book.Close()
			for file, want := range map[string][]string{
				"xl/workbook.xml":          {`name="` + tc.sheets[0] + `" sheetId="1"`, `name="` + tc.sheets[1] + `" sheetId="2"`},
				"xl/worksheets/sheet1.xml": {">Oak<", ">Ash<", `<c r="B2"><v>3</v></c>`, `<c r="B3"><v>6</v></c>`},
				"xl/worksheets/sheet2.xml": {">Elm<", `<c r="B2"><v>4</v></c>`},
			} {
				part, err := book.Open(file)
				if err != nil {
					t.Fatal(err)
				}
				data, err := io.ReadAll(part)
				part.Close()
				if err != nil {
					t.Fatal(err)
				}
				for _, fragment := range want {
					if !bytes.Contains(data, []byte(fragment)) {
						t.Errorf("%s lacks %q: %s", file, fragment, data)
					}
				}
			}
		})
	}
}

func TestWriteWorkbookRefusesTheWholeFile35f(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "grove.xlsx")
	if err := os.WriteFile(path, []byte("existing workbook"), 0o600); err != nil {
		t.Fatal(err)
	}
	tool := NewWriteFile(NewFileCoordinator(session.NewWorkspaceRegistry(), nil, nil))
	content := "# Valid\n| Name |\n| --- |\n| Oak |\n\n# Too long\n| Name |\n| --- |\n| " + strings.Repeat("x", 32_768) + " |"
	if _, err := tool.Call(context.Background(), &session.Session{Workspace: root}, map[string]any{
		"path": "grove.xlsx", "content": content,
	}); err == nil || !strings.Contains(err.Error(), `table 2 at line 7 ("Too long")`) {
		t.Fatalf("expected the second table's refusal, got %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "existing workbook" {
		t.Fatalf("existing file changed: %q, %v", data, err)
	}
}
