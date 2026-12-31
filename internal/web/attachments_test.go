package web

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"harness/internal/capture"
	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/ocr"
	"harness/internal/session"
)

func TestPendingUploadProvenance(t *testing.T) {
	server, _ := attachmentTestServer(t, nil)
	first := postAttachment(t, server, "a.txt", []byte("example")).Attachment
	for i := 1; i < len(server.attachmentState.uploads); i++ {
		postAttachment(t, server, fmt.Sprintf("copy%d.txt", i), []byte(fmt.Sprintf("content%d", i)))
	}
	state := &server.attachmentState
	state.identifyUpload("another", &first)
	if first.UserAttached {
		t.Fatal("trusted in a different chat")
	}
	start := time.Now()
	for i := 0; i < 1000; i++ {
		f := first
		state.identifyUpload("main", &f)
		if !f.UserAttached {
			t.Fatal("oldest pending upload missing")
		}
	}
	t.Logf("1000 lookups at %d pending uploads: %v", len(state.uploads), time.Since(start))
	resp := server.storeAttachment(caller{ctx: t.Context()}, "main", "", "mail.txt", []byte("mail"), false)
	if resp.status != 200 {
		t.Fatal(resp.status)
	}
	mail := resp.body.(attachmentResponse).Attachment
	state.identifyUpload("main", &mail)
	if mail.UserAttached {
		t.Fatal("mail treated as user upload")
	}
	reply := server.attach(phoneCaller("test", ""), "main", "", "phone.txt", []byte("phone"))
	if reply.status != 200 {
		t.Fatal(reply.status)
	}
	phone := reply.body.(attachmentResponse).Attachment
	state.identifyUpload("main", &phone)
	state.identifyUpload("main", &first)
	if !phone.UserAttached || first.UserAttached {
		t.Fatal("phone or eviction")
	}
}

func TestAttachmentsCollisionNumericSuffixAndSHA256Dedupe(t *testing.T) {
	server, workspace := attachmentTestServer(t, nil)
	first := postAttachment(t, server, "report.txt", []byte("first"))
	second := postAttachment(t, server, "report.txt", []byte("second"))
	reused := postAttachment(t, server, "report.txt", []byte("second"))
	if first.Path != "attachments/report.txt" || second.Path != "attachments/report (2).txt" {
		t.Fatalf("collision paths: first=%q second=%q", first.Path, second.Path)
	}
	if first.Kind != "text" || second.Kind != "text" || reused.Kind != "text" {
		t.Fatalf("classification missing from upload response: first=%q second=%q reused=%q", first.Kind, second.Kind, reused.Kind)
	}
	if reused.Path != second.Path || !reused.Reused || !strings.Contains(reused.Note, "identical attachment reused") {
		t.Fatalf("dedupe=%+v", reused)
	}
	data, err := os.ReadFile(filepath.Join(workspace, filepath.FromSlash(second.Path)))
	if err != nil || string(data) != "second" {
		t.Fatalf("stored second=%q, %v", data, err)
	}
}

func TestSVGAndUnknownUTF8AttachmentsStayTextAcrossMessageValidation(t *testing.T) {
	server, _ := attachmentTestServer(t, nil)
	for _, item := range []struct {
		name string
		data []byte
	}{
		{"agent.svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg"><text>Agent_b</text></svg>`)},
		{"operator.unknown", []byte("strict UTF-8 text: café\n")},
	} {
		uploaded := postAttachment(t, server, item.name, item.data)
		if uploaded.Kind != "text" || uploaded.Tier != "text" || strings.Contains(uploaded.Note, "binary") {
			t.Fatalf("%s upload=%+v", item.name, uploaded)
		}
		validated, err := server.validateMessageAttachments("main", []events.Attachment{uploaded.Attachment})
		if err != nil || len(validated) != 1 || validated[0].Kind != "text" {
			t.Fatalf("%s validated=%+v err=%v", item.name, validated, err)
		}
	}
}

func TestAttachmentsRefusesOversizeAndZIP(t *testing.T) {
	server, _ := attachmentTestServer(t, func(cfg *config.Config) { cfg.Tools.Attachments.MaxBytes = 4 })
	for _, item := range []struct {
		name string
		data []byte
		want int
	}{
		{"large.txt", []byte("12345"), http.StatusRequestEntityTooLarge},
		{"archive.zip", []byte("PK"), http.StatusBadRequest},
	} {
		request := multipartAttachmentRequest(t, server, item.name, item.data)
		response := httptest.NewRecorder()
		server.Handler().ServeHTTP(response, request)
		if response.Code != item.want {
			t.Fatalf("%s status=%d body=%s", item.name, response.Code, response.Body)
		}
		if item.name == "large.txt" && (!strings.Contains(response.Body.String(), "5") || !strings.Contains(response.Body.String(), "4")) {
			t.Fatalf("oversize refusal does not name file and limit: %s", response.Body)
		}
	}
}

func TestAttachmentsRequiresMutationToken(t *testing.T) {
	server, _ := attachmentTestServer(t, nil)
	request := multipartAttachmentRequest(t, server, "note.txt", []byte("hello"))
	request.Header.Del("X-AgentB-Mutation-Token")
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusUnauthorized || response.Body.Len() != 0 {
		t.Fatalf("status=%d body=%s", response.Code, response.Body)
	}
}

func TestAttachmentsDOCXCreatesReadableSidecar(t *testing.T) {
	server, workspace := attachmentTestServer(t, nil)
	var document bytes.Buffer
	writer := zip.NewWriter(&document)
	part, err := writer.Create("word/document.xml")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.WriteString(part, `<w:document xmlns:w="urn:w"><w:p><w:r><w:t>Attachment words</w:t></w:r></w:p></w:document>`)
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	result := postAttachment(t, server, "brief.docx", document.Bytes())
	if result.Tier != "office" || result.Sidecar != "attachments/brief.docx.txt" {
		t.Fatalf("result=%+v", result)
	}
	text, err := os.ReadFile(filepath.Join(workspace, "attachments", "brief.docx.txt"))
	if err != nil || !strings.Contains(string(text), "Attachment words") {
		t.Fatalf("sidecar=%q, %v", text, err)
	}
}

func TestAttachmentsPDFExtractionEndpointStoresUntrustedSidecar(t *testing.T) {
	extractor := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Fatalf("method=%s", r.Method)
		}
		_, _ = io.WriteString(w, "extracted PDF text")
	}))
	defer extractor.Close()
	server, workspace := attachmentTestServer(t, func(cfg *config.Config) {
		cfg.Connections[0].ExtractURL, cfg.Connections[0].AttachmentHandling = extractor.URL, "extract"
	})
	result := postAttachment(t, server, "paper.pdf", []byte("%PDF-1.1\n%%EOF\n"))
	if result.Tier != "extracted" || !strings.Contains(result.Note, "untrusted") {
		t.Fatalf("result=%+v", result)
	}
	checkPCCapture(t, workspace, "paper.pdf", "remote", 1)
	text, err := os.ReadFile(filepath.Join(workspace, "attachments", "paper.pdf.txt"))
	if err != nil || !strings.Contains(string(text), "untrusted: true") || !strings.Contains(string(text), "extracted PDF text") {
		t.Fatalf("sidecar=%q, %v", text, err)
	}
}

func TestAttachmentsImageOCRCreatesLabeledSidecar(t *testing.T) {
	server, workspace := attachmentTestServer(t, nil)
	server.attachmentState.ocrExtract = func(string) (string, error) { return "AgentB OCR words", nil }
	result := postAttachment(t, server, "screen.png", []byte("image bytes"))
	if result.Tier != "ocr" || result.Sidecar != "attachments/screen.png.txt" || !strings.Contains(result.Note, "layout not preserved") {
		t.Fatalf("result=%+v", result)
	}
	checkPCCapture(t, workspace, "screen.png", "windows_ocr", 1)
	text, err := os.ReadFile(filepath.Join(workspace, "attachments", "screen.png.txt"))
	if err != nil || !strings.Contains(string(text), "UNTRUSTED ATTACHMENT OCR") || !strings.Contains(string(text), "layout was not preserved") || !strings.Contains(string(text), "AgentB OCR words") {
		t.Fatalf("sidecar=%q, %v", text, err)
	}
}

func TestAttachmentsImageOCRNoTextIsNotSuccessfulExtraction(t *testing.T) {
	server, workspace := attachmentTestServer(t, nil)
	server.attachmentState.ocrExtract = func(string) (string, error) { return "", ocr.ErrNoText }
	result := postAttachment(t, server, "scene.png", []byte("image bytes"))
	if result.Tier != "binary" || result.Sidecar != "" || !strings.Contains(result.Note, "OCR found no text") {
		t.Fatalf("result=%+v", result)
	}
	if _, err := os.Stat(filepath.Join(workspace, "attachments", "scene.png.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected sidecar: %v", err)
	}
}

func TestAttachmentHandlingRoutesImageAgainstProbe(t *testing.T) {
	for _, test := range []struct {
		name     string
		handling string
		vision   string
		reads    bool
		wantTier string
		wantNote string
	}{
		{"switch off extracts", "auto", config.VisionRejected, false, "ocr", ""},
		{"switch off ignores accepted finding", "auto", config.VisionAcceptsUnreadable, false, "ocr", "accepts images but does not read them"},
		{"switch on stays native", "auto", config.VisionReadsImages, true, "native", ""},
		{"switch on overrides absent finding", "native", config.VisionRejected, true, "native", ""},
		{"extract overrides switch on", "extract", config.VisionReadsImages, true, "ocr", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			server, _ := attachmentTestServer(t, func(cfg *config.Config) {
				cfg.Connections[0].AttachmentHandling = test.handling
				cfg.Connections[0].Capabilities.ImageInput = test.vision != config.VisionRejected
				cfg.Connections[0].Capabilities.Vision = test.vision
				cfg.Connections[0].ReadsImages = test.reads
			})
			server.attachmentState.ocrExtract = func(string) (string, error) { return "words", nil }
			result := postAttachment(t, server, "screen.png", []byte("image bytes"))
			if result.Tier != test.wantTier {
				t.Fatalf("tier=%q, want %q; result=%+v", result.Tier, test.wantTier, result)
			}
			if test.wantNote != "" && !strings.Contains(result.Note, test.wantNote) {
				t.Fatalf("note=%q, want substring %q", result.Note, test.wantNote)
			}
		})
	}
}

func TestMessageAttachmentMetadataMustMatchWorkspaceFile(t *testing.T) {
	server, _ := attachmentTestServer(t, nil)
	uploaded := postAttachment(t, server, "note.txt", []byte("hello"))
	uploaded.Bytes++
	body, _ := json.Marshal(map[string]any{"session_id": "main", "text": "read it", "attachments": []any{uploaded.Attachment}})
	request := httptest.NewRequest(http.MethodPost, "/api/message", bytes.NewReader(body))
	authorizeMutation(request, server)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "metadata does not match") {
		t.Fatalf("status=%d body=%s", response.Code, response.Body)
	}
}

func TestExchangeFilesEnumeratesOnlyTopLevelRegularFiles(t *testing.T) {
	exchange := t.TempDir()
	_ = os.WriteFile(filepath.Join(exchange, "ready.txt"), []byte("ready"), 0o600)
	_ = os.Mkdir(filepath.Join(exchange, "nested"), 0o700)
	_ = os.WriteFile(filepath.Join(exchange, "nested", "hidden.txt"), []byte("hidden"), 0o600)
	server, _ := attachmentTestServer(t, func(cfg *config.Config) { cfg.Deliver.ExchangeFolder = exchange })
	request := httptest.NewRequest(http.MethodGet, "/api/exchange-files", nil)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "ready.txt") || strings.Contains(response.Body.String(), "hidden.txt") {
		t.Fatalf("status=%d body=%s", response.Code, response.Body)
	}
	escape := httptest.NewRequest(http.MethodGet, "/api/exchange-files?path=nested%2Fhidden.txt", nil)
	refused := httptest.NewRecorder()
	server.Handler().ServeHTTP(refused, escape)
	if refused.Code != http.StatusNotFound {
		t.Fatalf("nested status=%d body=%s", refused.Code, refused.Body)
	}
}

func attachmentTestServer(t *testing.T, modify func(*config.Config)) (*Server, string) {
	t.Helper()
	workspace := t.TempDir()
	cfg := config.Defaults(workspace)
	cfg.Connections[0].Model = "test"
	cfg.Connections[0].Context.NCtx = 32768
	cfg.Connections[0].Capabilities.Streaming = true
	cfg.Connections[0].Capabilities.ToolCalls = true
	cfg.Connections[0].Capabilities.OverflowBehavior = "error"
	if modify != nil {
		modify(&cfg)
	}
	data := t.TempDir()
	writers, err := events.NewWriters(filepath.Join(data, "logs"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writers.Close() })
	bus := events.NewBus()
	server := newTestServer(t, &cfg, filepath.Join(data, "harness.json"), t.TempDir(), RuntimeRoots{Workspace: workspace}, bus)
	registry := session.NewRegistry(bus, writers, server.Connection, 0, server.ConfigSnapshot)
	server.SetRegistry(registry)
	if _, err := registry.Create("main", cfg.Connections[0].ID, workspace); err != nil {
		t.Fatal(err)
	}
	return server, workspace
}

func postAttachment(t *testing.T, server *Server, name string, data []byte) attachmentResponse {
	t.Helper()
	request := multipartAttachmentRequest(t, server, name, data)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("upload %s status=%d body=%s", name, response.Code, response.Body)
	}
	var result attachmentResponse
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func multipartAttachmentRequest(t *testing.T, server *Server, name string, data []byte) *http.Request {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	_ = writer.WriteField("session_id", "main")
	part, err := writer.CreateFormFile("file", name)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write(data)
	_ = writer.Close()
	request := httptest.NewRequest(http.MethodPost, "/api/attachments", &body)
	request.Header.Set("Content-Type", writer.FormDataContentType())
	authorizeMutation(request, server)
	return request
}

// Item 2fj: on a connection with no document input and no extraction service, a
// PDF's text layer is read locally (the walk's walk-doc.pdf), and a PDF with no
// text layer is read by OCR page by page; the result names the route.
func TestAttachmentsPDFTextLayerAndScanAreReadLocally(t *testing.T) {
	walkDoc, err := os.ReadFile(filepath.Join("..", "attachment", "testdata", "walk-doc.pdf"))
	if err != nil {
		t.Fatal(err)
	}
	// 2wb: a native PDF is routed as a document and still has its text beside it.
	native, _ := attachmentTestServer(t, nil)
	if result := postAttachment(t, native, "walk-doc.pdf", walkDoc); result.Tier != "native" || result.Sidecar != "attachments/walk-doc.pdf.txt" {
		t.Fatalf("native result=%+v", result)
	}
	server, workspace := attachmentTestServer(t, func(cfg *config.Config) { cfg.Connections[0].AttachmentHandling = "extract" })
	result := postAttachment(t, server, "walk-doc.pdf", walkDoc)
	if result.Tier != "extracted" || result.Sidecar != "attachments/walk-doc.pdf.txt" || !strings.Contains(result.Note, "text layer") {
		t.Fatalf("text-layer result=%+v", result)
	}
	text, err := os.ReadFile(filepath.Join(workspace, "attachments", "walk-doc.pdf.txt"))
	if err != nil || !strings.Contains(string(text), "Walk PDF says orange 271") || !strings.Contains(string(text), "untrusted: true") || !strings.Contains(string(text), "by its text layer") {
		t.Fatalf("text-layer sidecar=%q, %v", text, err)
	}

	server.attachmentState.ocrPDF = func(_ context.Context, _ string, progress func(int, int)) (string, int, int, bool, error) {
		for page := 1; page <= 60; page++ {
			progress(page, 60)
		}
		return strings.Repeat("## Page 1\n\nscanned words\n", 60), 60, 60, false, nil
	}
	scan := []byte("%PDF-1.4\n1 0 obj<</Type/Catalog/Pages 2 0 R>>endobj\n2 0 obj<</Type/Pages/Kids[3 0 R]/Count 1>>endobj\n3 0 obj<</Type/Page/Parent 2 0 R/MediaBox[0 0 300 144]/Contents 4 0 R>>endobj\n4 0 obj<</Length 11>>stream\n0 0 m 1 1 l\nendstream endobj\ntrailer<</Root 1 0 R>>\n%%EOF\n")
	result = postAttachment(t, server, "scan.pdf", scan)
	if result.Tier != "ocr" || result.Pages != 60 || result.TotalPages != 60 || !strings.Contains(result.Note, "read by OCR page by page") {
		t.Fatalf("scan result=%+v", result)
	}
	checkPCCapture(t, workspace, "scan.pdf", "windows_pdf_ocr", 60)
	text, err = os.ReadFile(filepath.Join(workspace, "attachments", "scan.pdf.txt"))
	if err != nil || !strings.Contains(string(text), "scanned words") || !strings.Contains(string(text), "by OCR") {
		t.Fatalf("scan sidecar=%q, %v", text, err)
	}
	server.attachmentState.ocrPDF = func(context.Context, string, func(int, int)) (string, int, int, bool, error) {
		return strings.Repeat("## Page 1\n\nwords\n", 10), 10, 60, true, nil
	}
	stopped := postAttachment(t, server, "stopped.pdf", scan)
	text, err = os.ReadFile(filepath.Join(workspace, filepath.FromSlash(stopped.Sidecar)))
	if err != nil || !strings.HasSuffix(string(text), "stopped by the user after page 10 of 60\n") {
		t.Fatalf("stopped sidecar=%q err=%v", text, err)
	}

	server.attachmentState.ocrPDF = func(context.Context, string, func(int, int)) (string, int, int, bool, error) {
		return "", 0, 1, false, ocr.ErrNoText
	}
	result = postAttachment(t, server, "blank.pdf", scan)
	if result.Tier != "binary" || !strings.Contains(result.Note, "no text layer") {
		t.Fatalf("unreadable scan result=%+v", result)
	}
}

func checkPCCapture(t *testing.T, workspace, name, engine string, count int) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(workspace, "attachments", name+".capture.json"))
	if err != nil {
		t.Fatal(err)
	}
	r, err := capture.Decode(raw)
	if err != nil || r.Source.Engine != engine || len(r.Pages) != count || len(r.Images) != 1 || r.Images[0].Name != name || r.Text == "" {
		t.Fatalf("capture engine=%s pages=%d err=%v", r.Source.Engine, len(r.Pages), err)
	}
}
