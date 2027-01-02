package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"

	"harness/internal/broker"
)

// Only these operations cross a desktop link. Each is dispatched in process
// against the host. No URL, cookie, mutation token or operator identity from
// the opener is used to authorize a host request.
func desktopRoute(method, target string) (direct, ok bool) {
	u, err := url.ParseRequestURI(target)
	if err != nil || u.IsAbs() || u.Host != "" || u.RawPath != "" || path.Clean(u.Path) != u.Path || strings.Contains(u.Path, "\\") {
		return false, false
	}
	if method != "GET" && method != "POST" && method != "PUT" && method != "DELETE" && method != "PATCH" {
		return false, false
	}
	switch u.Path {
	case "/api/config/permissions", "/api/broker/account", "/api/broker/account/methods", "/api/events", "/api/state", "/api/stats", "/api/prompt-inspection", "/api/storage-usage", "/api/fonts", "/api/release-history":
		return false, method == "GET"
	case "/api/message", "/api/message/retry", "/api/message/withdraw", "/api/message/export", "/api/approve", "/api/stop",
		"/api/sessions", "/api/chats/tree", "/api/chats/search", "/api/schedules", "/api/repositories", "/api/workspaces",
		"/api/agents", "/api/config", "/api/config/dismiss-setup", "/api/agent-memory/remove", "/api/agent-memory/shared",
		"/api/connections", "/api/model/start", "/api/model/stop", "/api/model/larger", "/api/agent-network", "/api/file-undo",
		"/api/notifications", "/api/standing-grants", "/api/images/readiness", "/api/images/timing", "/api/images/test", "/api/local-score":
		return false, true
	case "/api/skills", "/api/attachments", "/api/attachments/stop", "/api/chats/delete-all", "/api/exchange-files", "/api/operator-files", "/api/delivered-svg", "/api/visualization-frame":
		return true, true
	}
	if strings.HasPrefix(u.Path, "/api/files/") {
		return true, true
	}
	for _, prefix := range []string{"/api/sessions/", "/api/workspaces/", "/api/agents/", "/api/connections/", "/api/tools/", "/api/stats/", "/api/runs/"} {
		if strings.HasPrefix(u.Path, prefix) {
			return false, true
		}
	}
	return false, false
}

// Frames are carried inside the existing authenticated session. File units use
// the same direct-only envelope as other multipart data, on both send paths.
type desktopFrame struct {
	Purpose     string   `json:"purpose,omitempty"`
	Kind        string   `json:"kind"`
	ID          string   `json:"id,omitempty"`
	Method      string   `json:"method,omitempty"`
	Target      string   `json:"target,omitempty"`
	ContentType string   `json:"content_type,omitempty"`
	Status      int      `json:"status,omitempty"`
	Data        []byte   `json:"data,omitempty"`
	End         bool     `json:"end,omitempty"`
	Seq         int      `json:"seq,omitempty"`
	Head        string   `json:"head,omitempty"`
	Entries     []string `json:"entries,omitempty"`
}

const desktopChunk = 32 << 10
const desktopStreams = 32

type desktopWriter struct {
	header http.Header
	status int
	ctx    context.Context
	id     string
	direct bool
	send   func(desktopFrame) error
}

func (w *desktopWriter) Header() http.Header { return w.header }
func (w *desktopWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}
func (w *desktopWriter) Flush() {} // Write sends each chunk immediately.
func (w *desktopWriter) frame(data []byte, end bool) error {
	if err := w.ctx.Err(); err != nil {
		return err
	}
	w.WriteHeader(http.StatusOK)
	kind := "desktop.response"
	if w.direct {
		kind = "part"
	}
	return w.send(desktopFrame{Kind: kind, ID: w.id, Status: w.status, ContentType: w.header.Get("Content-Type"), Data: data, End: end})
}
func (w *desktopWriter) Write(p []byte) (n int, err error) {
	for len(p) > 0 {
		size := min(len(p), desktopChunk)
		if err = w.frame(p[:size], false); err != nil {
			return
		}
		n += size
		p = p[size:]
	}
	return
}

// A host session owns its requests, including the event subscription. A
// disconnect tears all of them down without ending any chat run.
type desktopHost struct {
	mu      sync.Mutex
	calls   map[string]*desktopCall
	handler http.Handler
	send    func(desktopFrame) error
	allowed func() bool
	route   func() string
}
type desktopCall struct {
	cancel context.CancelFunc
	body   *io.PipeWriter
	direct bool
}

func (h *desktopHost) receive(ctx context.Context, frame desktopFrame) {
	if ctx.Err() != nil || !validDesktopKeyID(frame.ID) || len(frame.Data) > desktopChunk {
		return
	}
	h.mu.Lock()
	call := h.calls[frame.ID]
	if frame.Kind == "desktop.cancel" {
		if call != nil {
			call.cancel()
			_ = call.body.CloseWithError(context.Canceled)
		}
		h.mu.Unlock()
		return
	}
	if frame.Kind != "desktop.request" && frame.Kind != "part" {
		h.mu.Unlock()
		return
	}
	if frame.Target == "" {
		h.mu.Unlock()
		if call == nil || call.direct != (frame.Kind == "part") {
			return
		}
		if len(frame.Data) > 0 {
			_, _ = call.body.Write(frame.Data)
		}
		if frame.End {
			_ = call.body.Close()
		}
		return
	}
	direct, ok := desktopRoute(frame.Method, frame.Target)
	if !ok || !h.allowed() || direct && (frame.Kind != "part" || h.route() == broker.RouteRelay) || call != nil || len(h.calls) >= desktopStreams {
		h.mu.Unlock()
		_ = h.send(desktopFrame{Kind: "desktop.response", ID: frame.ID, Status: http.StatusForbidden, End: true})
		return
	}
	requestCtx, cancel := context.WithCancel(ctx)
	reader, writer := io.Pipe()
	call = &desktopCall{cancel: cancel, body: writer, direct: direct}
	if h.calls == nil {
		h.calls = make(map[string]*desktopCall)
	}
	h.calls[frame.ID] = call
	h.mu.Unlock()
	if frame.End {
		_ = writer.Close()
	}
	go func() {
		defer func() { cancel(); _ = reader.Close(); h.mu.Lock(); delete(h.calls, frame.ID); h.mu.Unlock() }()
		stop := context.AfterFunc(requestCtx, func() { _ = writer.CloseWithError(context.Canceled) })
		defer stop()
		w := &desktopWriter{ctx: requestCtx, id: frame.ID, header: make(http.Header), send: h.send, direct: direct}
		req, err := http.NewRequestWithContext(requestCtx, frame.Method, frame.Target, reader)
		if err != nil {
			w.WriteHeader(400)
		} else {
			req.Header.Set("Content-Type", frame.ContentType)
			req.RequestURI = frame.Target
			h.handler.ServeHTTP(w, req)
		}
		_ = w.frame(nil, true)
	}()
}

type desktopResponse struct {
	frames chan desktopFrame
	done   chan struct{}
}

func (d *desktopWindow) receive(raw []byte) {
	var f desktopFrame
	if json.Unmarshal(raw, &f) != nil {
		return
	}
	if f.Kind == "desktop.roster" {
		d.sync(f)
		return
	}
	if d.purpose.Load() == jobLease {
		d.handleJob(f)
		return
	}
	if f.Kind != "desktop.response" && f.Kind != "part" || len(f.Data) > desktopChunk || f.Status < 200 || f.Status > 599 {
		return
	}
	d.mu.Lock()
	reply := d.pending[f.ID]
	d.mu.Unlock()
	if reply == nil {
		return
	}
	select {
	case reply.frames <- f:
	case <-reply.done:
	case <-d.ctx.Done():
	}
}

func (d *desktopWindow) send(ctx context.Context, frame desktopFrame) error {
	if d.purpose.Load() == jobLease {
		if frame.Kind == "desktop.roster" {
			frame.Purpose = jobProtocol
		} else if frame.Kind != jobProtocol && frame.Kind != "part" || frame.Target != "" || frame.Method != "" {
			return errJobFrame
		}
	}
	raw, err := json.Marshal(frame)
	if err != nil {
		return err
	}
	return d.device.Send(ctx, raw)
}

func (d *desktopWindow) forward(w http.ResponseWriter, r *http.Request, target string) {
	if d.purpose.Load() == jobLease {
		http.Error(w, "job link", http.StatusForbidden)
		return
	}
	direct, ok := desktopRoute(r.Method, target)
	if !ok {
		writeError(w, 403, "Use this setting on the host.", "desktop")
		return
	}
	if direct && d.device.Route() == broker.RouteRelay {
		writeError(w, 409, "Files need a direct connection.", "desktop")
		return
	}
	id := randomDesktopID()
	reply := &desktopResponse{frames: make(chan desktopFrame, 8), done: make(chan struct{})}
	d.mu.Lock()
	if len(d.pending) >= desktopStreams {
		d.mu.Unlock()
		writeError(w, 503, "The machine is busy.", "desktop")
		return
	}
	d.pending[id] = reply
	d.mu.Unlock()
	defer func() { d.mu.Lock(); delete(d.pending, id); close(reply.done); d.mu.Unlock() }()
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stop := context.AfterFunc(d.ctx, cancel)
	defer stop()
	kind := "desktop.request"
	if direct {
		kind = "part"
	}
	body := r.Body != nil && r.Body != http.NoBody && r.ContentLength != 0
	f := desktopFrame{Kind: kind, ID: id, Target: target, Method: r.Method, ContentType: r.Header.Get("Content-Type"), End: !body}
	err := d.send(ctx, f)
	finished := false
	defer func() {
		if !finished && d.ctx.Err() == nil {
			_ = d.send(d.ctx, desktopFrame{Kind: "desktop.cancel", ID: id})
		}
	}()
	if body && err == nil {
		buf := make([]byte, desktopChunk)
		for err == nil {
			n, readErr := r.Body.Read(buf)
			if readErr != nil && !errors.Is(readErr, io.EOF) {
				err = readErr
				break
			}
			err = d.send(ctx, desktopFrame{Kind: kind, ID: id, Data: buf[:n], End: readErr != nil})
			if readErr != nil {
				break
			}
		}
	}
	started := false
	for err == nil {
		select {
		case <-ctx.Done():
			err = ctx.Err()
		case part := <-reply.frames:
			if !started {
				started = true
				desktopHeaders(w.Header(), target, part.ContentType)
				w.WriteHeader(part.Status)
			}
			if len(part.Data) > 0 {
				_, err = w.Write(part.Data)
			}
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
			if part.End {
				finished = true
				return
			}
		}
	}
	if !started {
		writeError(w, 502, "Machine disconnected. Open it again.", "desktop")
	}
}

// The remote machine cannot set cookies, redirect or serve active content
// under the opening window's origin.
func desktopHeaders(h http.Header, target, media string) {
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	p, _, _ := strings.Cut(target, "?")
	switch {
	case p == "/api/events":
		h.Set("Content-Type", "text/event-stream")
	case p == "/api/visualization-frame":
		h.Set("Content-Type", "text/html; charset=utf-8")
		h.Set("Content-Security-Policy", "default-src 'none'; sandbox allow-scripts; script-src 'unsafe-inline'; style-src 'unsafe-inline'; frame-ancestors 'self'")
		h.Del("X-Frame-Options")
	case p == "/api/delivered-svg":
		h.Set("Content-Type", "image/svg+xml")
	case strings.HasPrefix(p, "/api/files/") && !strings.HasPrefix(p, "/api/files/captures/"):
		switch media {
		case "image/png", "image/jpeg", "image/webp", "image/gif":
			h.Set("Content-Type", media)
		default:
			h.Set("Content-Type", "application/octet-stream")
			h.Set("Content-Disposition", "attachment")
		}
	default:
		h.Set("Content-Type", "application/json")
	}
}
