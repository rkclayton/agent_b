package web

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"harness/internal/frame"
	"harness/internal/projection"
	"harness/internal/session"
	"harness/internal/tools"
)

type exportInput struct {
	Session string `json:"session_id"`
	Key     string `json:"entry_key"`
}

func (s *Server) exportAnswer(w http.ResponseWriter, r *http.Request) {
	pageOp(w, r, func(c caller, b exportInput) reply {
		out := s.exportTables(c, b)
		if out.status == http.StatusOK {
			w.Header().Set("Cache-Control", "no-store")
		}
		return out
	})
}

func (s *Server) exportTables(_ caller, b exportInput) reply {
	item, ok := s.registry.Get(b.Session)
	if !ok || !strings.HasPrefix(b.Key, "tool:") || len(b.Key) > 256 {
		return notFoundReply()
	}
	entry, ok := s.retainedToolResult(b.Session, b.Key)
	if !ok || entry.Name != "visualization" || entry.Result["ok"] != true || entry.Args == nil {
		return notFoundReply()
	}
	html, _ := (*entry.Args)["html"].(string)
	tables, err := frame.Export(html, tools.NewVisualization(s.VisualizationSource).ExportSource(item))
	if err != nil {
		return errorReply(410, "Full source rows unavailable", "entry_key")
	}
	return jsonReply(200, map[string]any{"tables": tables})
}

// visualizationFrame serves one finished frame (item 38k) as its own sealed document. The
// agent's scripts run (operator 2026-12-15 13:15); the frame has no origin of its own, so it
// cannot reach the app, its storage or the page, and its policy lets nothing load or connect.
// Its stylesheet and fonts are inside the document. A small script of the app's reports the
// frame's height and passes a link click to the page, which opens only the frame's own links.
func (s *Server) visualizationFrame(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		method(w)
		return
	}
	query := r.URL.Query()
	id, key := query.Get("session"), query.Get("entry_key")
	if id == "" || !strings.HasPrefix(key, "tool:") || len(id) > 160 || len(key) > 256 {
		http.NotFound(w, r)
		return
	}
	entry, ok := s.retainedToolResult(id, key)
	if !ok && s.replay == nil && s.registry != nil && s.registry.Has(id) {
		if _, _, hydrated := s.openProjectedChat(id); hydrated {
			entry, ok = s.retainedToolResult(id, key)
		}
	}
	record, _ := entry.Result["visualization"].(map[string]any)
	body, _ := record["html"].(string)
	if !ok || entry.Name != "visualization" || entry.Result["ok"] != true || record == nil {
		http.NotFound(w, r)
		return
	}
	if display, ok := s.displayFrame(id, entry); ok {
		body = display.HTML
		w.Header().Set("X-Frame-Style", display.Style)
	}
	w.Header().Set("Content-Security-Policy", frameSeal)
	w.Header().Set("X-Frame-Options", "SAMEORIGIN")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	style := s.frameStyle()
	if palette := query.Get("palette"); len(palette) > 0 && len(palette) <= 69 {
		var theme strings.Builder
		colors := strings.Split(palette, ",")
		for i, key := range []string{"ink", "soft", "mute", "signal", "trace", "alarm", "blue", "well", "bezel", "hair"} {
			if i < len(colors) && frameColor.MatchString(colors[i]) {
				fmt.Fprintf(&theme, "--%s:#%s;", key, colors[i])
			}
		}
		style += ":root{" + theme.String() + "}"
	}
	_, _ = fmt.Fprintf(w, `<!doctype html><html><head><meta charset="utf-8"><meta name="color-scheme" content="dark"><style>%s</style><script>%s</script></head><body class="ab-frame">%s</body></html>`, style, frameHelper, body)
}

var frameColor = regexp.MustCompile("^[a-fA-F0-9]{6}$")

// frameSeal is the frame's own policy: scripts run, with no origin (sandbox without
// allow-same-origin), no network of any kind, no forms, no popups and no navigation of
// the app; images and fonts only from inside the document.
const frameSeal = "sandbox allow-scripts; default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; font-src data:; img-src data:; connect-src 'none'; media-src 'none'; worker-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'self'"

// frameHelper runs first in every frame: it tells the page the frame's height, and turns
// a real click on a link into a request the page answers by opening that link.
const frameHelper = `(()=>{const say=m=>parent.postMessage(Object.assign({abFrame:1},m),"*");` +
	`const size=()=>say({height:Math.max(document.body.scrollHeight,Math.ceil(document.body.getBoundingClientRect().height))});` +
	`const describe=()=>{const filled=!!document.querySelector(".ab-table,.ab-chart");say({csv:filled||!!document.querySelector("table"),filled,title:document.querySelector("h1,h2,h3,caption,figcaption")?.textContent.slice(0,100)})};` +
	`addEventListener("resize",size);addEventListener("DOMContentLoaded",()=>{new ResizeObserver(size).observe(document.body);let pending=false;new MutationObserver(()=>{if(!pending){pending=true;requestAnimationFrame(()=>{pending=false;size();describe()})}}).observe(document.body,{childList:true,subtree:true,characterData:true});size();describe()});addEventListener("load",describe);` +
	`addEventListener("message",e=>{if(e.source!==parent||e.data!=="answer.tables")return;let left=4<<20;try{const tables=[];let heading="";for(const t of document.querySelectorAll("h1,h2,h3,h4,h5,h6,table,figure.ab-chart")){if(t.matches("h1,h2,h3,h4,h5,h6")){heading=t.textContent;continue}if(tables.length>=64)throw Error();const name=(t.querySelector("caption,figcaption")?.textContent||heading).slice(0,128);if(t.matches("figure.ab-chart,table.ab-table"))tables.push({name,filled:true});else tables.push({name,rows:Array.from(t.rows,r=>Array.from(r.cells,c=>{const s=c.textContent;if((left-=s.length+8)<0)throw Error();return s}))})}parent.postMessage({abTables:1,tables},"*")}catch{parent.postMessage({abTables:1},"*")}});` +
	`addEventListener("click",e=>{const a=e.target.closest&&e.target.closest("a[href]");if(!a)return;e.preventDefault();if(e.isTrusted)say({open:a.href})},true)})()`

func (s *Server) FinishedStyle() string                  { return s.frameStyle() }
func (s *Server) FinishedFolderLabel(path string) string { return s.chats.FinishedFolderLabel(path) }
func (s *Server) RefreshFinishedFolders() error          { _, err := s.chats.PhoneCatalog(); return err }

var frameStyleOnce struct {
	sync.Once
	css string
}

// frameStyle is web/css/frame.css with its fonts inside it, read once: the frame has no
// origin, so it cannot fetch them from the app.
func (s *Server) frameStyle() string {
	frameStyleOnce.Do(func() {
		css, err := os.ReadFile(filepath.Join(s.webDir, "css", "frame.css"))
		if err != nil {
			return
		}
		frameStyleOnce.css = fontURL.ReplaceAllStringFunc(string(css), func(found string) string {
			name := fontURL.FindStringSubmatch(found)[1]
			data, err := os.ReadFile(filepath.Join(s.webDir, "assets", "fonts", filepath.Base(name)))
			if err != nil {
				return "none"
			}
			return `url("data:font/woff2;base64,` + base64.StdEncoding.EncodeToString(data) + `")`
		})
		frameStyleOnce.css = strings.ReplaceAll(frameStyleOnce.css, "</", `<\/`)
	})
	return frameStyleOnce.css
}

var fontURL = regexp.MustCompile(`url\("\.\./assets/fonts/([a-z0-9-]+\.woff2)"\)`)

// VisualizationSource resolves a successful authorized result in the active chat.
func (s *Server) VisualizationSource(item *session.Session, id string) (string, bool) {
	if s.projector == nil {
		return "", false
	}
	entry, ok := s.projector.RecentToolResult(item.ID, "tool:"+id)
	if !ok || entry.Result["ok"] != true {
		return "", false
	}
	digest, _ := entry.Result["visualization_source_sha256"].(string)
	if digest == "" {
		if entry.Result["result_too_large"] == true {
			return "", false
		}
		return visualizationEntrySource(entry, entry.Content)
	}
	// Files rotate at a fixed bound. Verify the archived range before use so
	// an overwritten location can never be mistaken for this response.
	path, _ := entry.Result["saved_path"].(string)
	offset, size := storedResultInt(entry.Result["saved_offset"]), storedResultInt(entry.Result["saved_bytes"])
	if retained, _ := entry.Result["saved_storage_path"].(string); retained != "" {
		path, offset = retained, storedResultInt(entry.Result["saved_storage_offset"])
	}
	if retained, _ := entry.Result["visualization_saved_path"].(string); retained != "" {
		path = retained
		offset, size = storedResultInt(entry.Result["visualization_saved_offset"]), storedResultInt(entry.Result["visualization_saved_bytes"])
	}
	if session.IsImmutableResultID(path) {
		if offset != 1 || size < 1 || size > tools.RetainedSourceLimit(entry.Name) {
			return "", false
		}
		content, err := item.ReadRetainedResult(path)
		if err != nil || len(content) != size || fmt.Sprintf("%x", sha256.Sum256(content)) != digest {
			return "", false
		}
		return visualizationEntrySource(entry, string(content))
	}
	if path != session.SavedToolResultDir+"/results-1.txt" && path != session.SavedToolResultDir+"/results-2.txt" {
		return "", false
	}
	if offset < 1 || size < 1 || size > tools.RetainedSourceLimit(entry.Name) {
		return "", false
	}
	filename := filepath.Join(item.ToolResultDirectory(), filepath.Base(path))
	if info, err := os.Lstat(filename); err != nil || !info.Mode().IsRegular() {
		return "", false
	}
	file, err := os.Open(filename)
	if err != nil {
		return "", false
	}
	defer file.Close()
	content := make([]byte, size)
	if _, err := file.ReadAt(content, int64(offset-1)); err != nil || fmt.Sprintf("%x", sha256.Sum256(content)) != digest {
		return "", false
	}
	return visualizationEntrySource(entry, string(content))
}

func visualizationEntrySource(entry projection.ChatEntry, content string) (string, bool) {
	source, ok := tools.VisualizationResult(entry.Name, content)
	if !ok || entry.Args == nil {
		return source, ok
	}
	args := *entry.Args
	var label string
	switch entry.Name {
	case "read_file":
		if path, _ := args["path"].(string); path != "" {
			label = filepath.Base(path)
		}
	case "call_service":
		label, _ = args["service"].(string)
		if strings.ContainsAny(label, "/\\:@?#") {
			label = ""
		}
	}
	if label != "" && len(label) <= 100 && strings.HasPrefix(strings.TrimSpace(source), "{") {
		encoded, _ := json.Marshal(label)
		source = `{"source_label":` + string(encoded) + "," + strings.TrimSpace(source)[1:]
	}
	return source, true
}

func storedResultInt(value any) int {
	switch value := value.(type) {
	case int:
		return value
	case float64:
		if value > 0 && value <= 64<<20 {
			return int(value)
		}
	}
	return 0
}
