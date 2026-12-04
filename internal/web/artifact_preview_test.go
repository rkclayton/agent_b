package web

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"harness/internal/projection"
	"harness/internal/session"
	"harness/internal/tools"
)

func TestArtifactPreviewUsesTheExistingFileScopeAndKeepsTheDownload(t *testing.T) {
	workspace, other := t.TempDir(), t.TempDir()
	var csv strings.Builder
	csv.WriteString("Name,Value,Notes\r\n")
	for index := range 12000 {
		fmt.Fprintf(&csv, "Row %d,%d,\"Unicode café, quoted\"\r\n", index+1, index)
	}
	write := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(workspace, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("report.csv", []byte(csv.String()))
	write("wide.csv", []byte(strings.Repeat("Label,", 80)+"Last\n"+strings.Repeat("value,", 80)+"Late cell\n"))
	write("details.json", []byte(`{"section":{"amount":42},"items":[1,null]}`))
	write("unsupported.md", []byte("ordinary file"))
	writer := tools.NewWriteFile(tools.NewFileCoordinator(session.NewWorkspaceRegistry(), nil, nil))
	const book = "## First\n\n| Name | Count |\n| --- | --- |\n| Apr | 7 |\n\n## Second\n\n| Team | Notes |\n| --- | --- |\n| Blue | café |"
	if _, err := writer.Call(context.Background(), &session.Session{Workspace: workspace, LastSeen: map[string]time.Time{}}, map[string]any{"path": "report.xlsx", "content": book}); err != nil {
		t.Fatal(err)
	}
	wideBook := strings.Repeat("| Label ", 80) + "| Last |\n" + strings.Repeat("| --- ", 81) + "|\n" + strings.Repeat("| value ", 80) + "| Late cell |"
	if _, err := writer.Call(context.Background(), &session.Session{Workspace: workspace, LastSeen: map[string]time.Time{}}, map[string]any{"path": "wide.xlsx", "content": wideBook}); err != nil {
		t.Fatal(err)
	}

	server := &Server{roots: RuntimeRoots{Workspace: workspace}, replay: &projection.Replay{Sessions: map[string]projection.Snapshot{
		"fixture": {Workspace: workspace}, "other": {Workspace: other},
	}}}
	request := func(path string, want int) *httptest.ResponseRecorder {
		t.Helper()
		result := httptest.NewRecorder()
		server.file(result, httptest.NewRequest(http.MethodGet, path, nil))
		if result.Code != want {
			t.Fatalf("%s: %d %s", path, result.Code, result.Body.String())
		}
		return result
	}
	type preview struct {
		Kind            string
		Headers, Sheets []string
		Rows            [][]string
		Next            int
		NextColumn      int `json:"next_column"`
	}
	var result preview
	csvPage := request("/api/files/report.csv?session=fixture&preview=1&expanded=1&offset=11900", http.StatusOK)
	if err := json.Unmarshal(csvPage.Body.Bytes(), &result); err != nil || len(result.Rows) != 80 || result.Rows[0][0] != "Row 11901" || result.Rows[0][2] != "Unicode café, quoted" || result.Next != 11980 {
		t.Fatalf("late CSV page: %v, %s", err, csvPage.Body.String())
	}
	for _, path := range []string{"wide.csv", "wide.xlsx"} {
		address := "/api/files/" + path + "?session=fixture&preview=1&expanded=1"
		var wide preview
		firstColumns := request(address, http.StatusOK)
		if err := json.Unmarshal(firstColumns.Body.Bytes(), &wide); err != nil || wide.NextColumn != 80 || len(wide.Headers) != 80 {
			t.Fatalf("%s first columns: %v, %+v", path, err, wide)
		}
		laterColumns := request(address+"&column=80", http.StatusOK)
		wide = preview{}
		if err := json.Unmarshal(laterColumns.Body.Bytes(), &wide); err != nil || wide.NextColumn != 0 || len(wide.Headers) != 1 || wide.Headers[0] != "Last" || len(wide.Rows) != 1 || wide.Rows[0][0] != "Late cell" {
			t.Fatalf("%s later columns: %v, %+v", path, err, wide)
		}
	}
	xlsxPage := request("/api/files/report.xlsx?session=fixture&preview=1&sheet=1", http.StatusOK)
	if err := json.Unmarshal(xlsxPage.Body.Bytes(), &result); err != nil || len(result.Sheets) != 2 || result.Sheets[1] != "Second" || result.Headers[0] != "Team" || result.Rows[0][1] != "café" {
		t.Fatalf("workbook page: %v, %s", err, xlsxPage.Body.String())
	}
	if result := request("/api/files/details.json?session=fixture&preview=1", http.StatusOK); !strings.Contains(result.Body.String(), `"section":{"amount":42}`) {
		t.Fatalf("JSON preview: %s", result.Body.String())
	}
	request("/api/files/report.csv?session=other&preview=1", http.StatusNotFound)
	request("/api/files/unsupported.md?session=fixture&preview=1", http.StatusUnprocessableEntity)
	if result := request("/api/files/report.csv?session=fixture", http.StatusOK); result.Body.String() != csv.String() || !strings.HasPrefix(result.Header().Get("Content-Disposition"), "attachment") {
		t.Fatal("CSV download changed")
	}

	if runtime.GOOS == "windows" {
		sample := os.Getenv("AGENTB_ARTIFACT_TEST_PDF")
		original := previewTestPDF()
		if sample != "" {
			var err error
			original, err = os.ReadFile(sample)
			if err != nil {
				t.Fatal(err)
			}
		}
		write("sample.pdf", original)
		for page := 1; page <= 2; page++ {
			response := request(fmt.Sprintf("/api/files/sample.pdf?session=fixture&preview=1&page=%d", page), http.StatusOK)
			var preview struct {
				Kind, Image string
				Pages, Page int
			}
			if err := json.Unmarshal(response.Body.Bytes(), &preview); err != nil || preview.Pages != 2 || preview.Page != page || preview.Kind != "pdf" {
				t.Fatalf("PDF page metadata: %+v %v", preview.Pages, err)
			}
			raster, err := base64.StdEncoding.DecodeString(preview.Image)
			if err != nil {
				t.Fatal(err)
			}
			image, err := png.DecodeConfig(bytes.NewReader(raster))
			if err != nil || max(image.Width, image.Height) > 600 || min(image.Width, image.Height) < 100 {
				t.Fatalf("PDF image: %v %v", image, err)
			}
			if output := os.Getenv("AGENTB_ARTIFACT_TEST_PDF_OUTPUT"); output != "" {
				if err := os.WriteFile(filepath.Join(output, fmt.Sprintf("rendered-page-%d.png", page)), raster, 0o600); err != nil {
					t.Fatal(err)
				}
			}
		}
		if result := request("/api/files/sample.pdf?session=fixture", http.StatusOK); !bytes.Equal(result.Body.Bytes(), original) {
			t.Fatal("PDF download changed")
		}
		write("bad.pdf", []byte("unreadable fixture"))
		request("/api/files/bad.pdf?session=fixture&preview=1", http.StatusUnprocessableEntity)
	}
}

func previewTestPDF() []byte {
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R 4 0 R] /Count 2 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 300] /Resources << >> /Contents 5 0 R >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 300] /Resources << >> /Contents 6 0 R >>",
	}
	for _, ink := range []string{"0.2", "0.7"} {
		commands := ink + " g\n20 40 100 150 re f\n"
		objects = append(objects, fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", len(commands), commands))
	}
	var output bytes.Buffer
	output.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objects))
	for i, object := range objects {
		offsets[i] = output.Len()
		fmt.Fprintf(&output, "%d 0 obj\n%s\nendobj\n", i+1, object)
	}
	xref := output.Len()
	fmt.Fprintf(&output, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, offset := range offsets {
		fmt.Fprintf(&output, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&output, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, xref)
	return output.Bytes()
}
