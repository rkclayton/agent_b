// Package loopback is the one piece a browser sign-in answer arrives on: one
// listener on 127.0.0.1, for one sign-in, ending when its answer lands. The
// Gmail and Calendar sign-in (internal/google) and the account provider
// sign-in (internal/web) share it; there is no second copy.
package loopback

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"
)

// Listener is one answer on 127.0.0.1 for one sign-in.
type Listener struct {
	ln        net.Listener
	srv       *http.Server
	path      string
	match     func(url.Values) bool
	page      func(url.Values) string
	answers   chan url.Values
	mu        sync.Mutex
	answered  bool
	done      chan struct{}
	closeOnce sync.Once
}

// Listen starts the listener on a free port of 127.0.0.1 only, for one path.
// match refuses an answer that is not the one this listener started with: it
// gets a plain 404 and changes nothing. page runs once, for the one matching
// answer, and its line is what the browser tab shows.
func Listen(path string, match func(url.Values) bool, page func(url.Values) string) (*Listener, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	if _, portText, splitErr := net.SplitHostPort(ln.Addr().String()); splitErr == nil {
		if port, convErr := strconv.Atoi(portText); convErr == nil && port < 1024 {
			_ = ln.Close()
			return nil, errors.New("the local sign-in port is below 1024")
		}
	}
	l := &Listener{ln: ln, path: path, match: match, page: page, answers: make(chan url.Values, 1), done: make(chan struct{})}
	l.srv = &http.Server{Handler: http.HandlerFunc(l.serve), ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = l.srv.Serve(ln) }()
	return l, nil
}

// Base is the address a return address is built from: http://127.0.0.1:port.
func (l *Listener) Base() string { return "http://" + l.ln.Addr().String() }

func (l *Listener) serve(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != l.path {
		http.NotFound(w, r) // a wrong path is a plain 404 and changes nothing
		return
	}
	values := r.URL.Query()
	if r.Method == http.MethodPost {
		_ = r.ParseForm()
		values = r.Form
	}
	if l.match != nil && !l.match(values) {
		http.NotFound(w, r) // an answer that is not the one started changes nothing
		return
	}
	l.mu.Lock()
	if l.answered {
		l.mu.Unlock()
		http.NotFound(w, r) // one answer is read; a second changes nothing
		return
	}
	l.answered = true
	l.mu.Unlock()
	text := ""
	if l.page != nil {
		text = l.page(values)
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = io.WriteString(w, text)
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
	select { // the answer is known before the listener ends, so a waiting Answer never misses it
	case l.answers <- values:
	default:
	}
	l.end() // the one answer ends it: no second answer gets in, and the page stands
}

// Answer waits for the one matching answer and ends the listener when it gets
// it, when ctx ends, or when Close is called. An answer already delivered wins
// over a listener that has ended. The code and the verifier are values of what
// comes back; nothing here is logged.
func (l *Listener) Answer(ctx context.Context) (url.Values, error) {
	select {
	case values := <-l.answers:
		l.Close()
		return values, nil
	default:
	}
	select {
	case values := <-l.answers:
		l.Close()
		return values, nil
	case <-ctx.Done():
		l.Close()
		return nil, ctx.Err()
	case <-l.done:
		l.Close()
		return nil, errors.New("the sign-in listener ended")
	}
}

// Close ends the listener for good. Success, an error, Back, a new sign-in
// starting, the app quitting and the challenge expiring all end it; calling
// Close any number of times is fine.
func (l *Listener) Close() { l.end() }

func (l *Listener) end() {
	l.closeOnce.Do(func() {
		close(l.done)
		_ = l.ln.Close() // no new answer arrives; the one already written stands
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = l.srv.Shutdown(ctx)
		}()
	})
}