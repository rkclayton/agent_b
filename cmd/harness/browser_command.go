package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"harness/internal/hostplatform"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const browserIdle = 10 * time.Minute
const browserCloseGrace = 10 * time.Second
const browserOwnerEnv = "AGENTB_BROWSER_HOST"

type browserState struct {
	PID, Port      int
	Created        int64
	WatcherPID     int
	WatcherCreated int64
}
type browserSocket struct {
	net.Conn
	reader *bufio.Reader
	id     int
}

func browserUsage() string {
	return "usage: browser start | stop | nav <url> | eval <js> | text | screenshot | click <selector|text> | fill <selector|text> <value> | press <key> | wait <selector|text|ms> | pick <text>"
}

func runBrowserCommand(args []string) int {
	if len(args) == 0 {
		fmt.Println(browserUsage())
		return 0
	}
	cwd, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if args[0] == "watch" && len(args) == 2 {
		browserWatch(args[1], nil)
		return 0
	}
	if args[0] == "watch-owned" && len(args) == 4 {
		owner, _ := strconv.Atoi(args[2])
		created, _ := strconv.ParseInt(args[3], 10, 64)
		browserWatchOwner(args[1], owner, created)
		return 0
	}
	if args[0] == "serve-workspace" && len(args) == 1 && runtime.GOOS == "windows" {
		statePath, profile := browserPaths(cwd)
		if err := serveWorkspaceBrowser(statePath, profile, cwd); err != nil {
			fmt.Fprintln(os.Stderr, "browser workspace:", err)
			return 1
		}
		return 0
	}
	statePath, profile := browserPaths(cwd)
	if args[0] == "start" {
		if err := startBrowser(statePath, profile, cwd); err != nil {
			fmt.Fprintln(os.Stderr, "browser:", err)
			return 1
		}
		fmt.Println("browser started — about:blank")
		return 0
	}
	state, err := readBrowserState(statePath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "browser: not started; run browser start")
		return 1
	}
	if args[0] == "stop" {
		stopBrowser(statePath, profile, state)
		fmt.Println("browser stopped")
		return 0
	}
	_ = os.Chtimes(statePath, time.Now(), time.Now())
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	socket, err := connectBrowser(ctx, state.Port)
	if err != nil {
		fmt.Fprintln(os.Stderr, "browser:", err)
		return 1
	}
	defer socket.Close()
	if err := browserVerb(ctx, socket, cwd, args); err != nil {
		fmt.Fprintln(os.Stderr, "browser:", err)
		return 1
	}
	return 0
}

func stopBrowser(statePath, profile string, state browserState, kept ...bool) {
	defer func() {
		if state.WatcherPID > 0 && state.WatcherPID != os.Getpid() {
			deadline := time.Now().Add(2 * time.Second)
			for processRunning(state.WatcherPID, state.WatcherCreated) && time.Now().Before(deadline) {
				time.Sleep(10 * time.Millisecond)
			}
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	if !processRunning(state.PID, state.Created) {
		cancel()
		_ = os.Remove(statePath)
		return
	}
	// Port 0 is the kept browser: its owner has closed the pipe, which ends it.
	if state.Port > 0 {
		if socket, err := connectBrowser(ctx, state.Port); err == nil {
			_, _ = socket.call(ctx, "Browser.close", nil)
			socket.Close()
		}
	}
	cancel()
	created := state.Created
	// Edge closing its profile can take several seconds on a busy machine; killing
	// it sooner leaves its child processes holding the profile, and the next start
	// on that profile then never opens its endpoint (item 34v).
	deadline := time.Now().Add(browserCloseGrace)
	for processRunning(state.PID, created) && time.Now().Before(deadline) {
		time.Sleep(25 * time.Millisecond)
	}
	if processRunning(state.PID, created) {
		killBrowserProcess(state.PID)
		// item 351: wait for the kill to land; a browser still listed as running makes
		// the cache trim that follows refuse ("browser is still running") and leave the
		// cache over its bound — the one loaded failure of TestBrowserCacheSetting2ym
		for kill := time.Now().Add(2 * time.Second); processRunning(state.PID, created) && time.Now().Before(kill); {
			time.Sleep(25 * time.Millisecond)
		}
	}
	_ = os.Remove(statePath)
	if len(kept) == 0 || !kept[0] {
		_ = os.RemoveAll(profile)
	}
}

// startsHelpers is false only in a test binary, set by its TestMain whatever the binary is
// called: started with "browser watch …" it would run every test again (item 3ce).
var startsHelpers = true

// keptBrowserHandshakeTimeout is how long one instance may stay silent on its pipe before it
// counts as not answering; the never-answers test shortens it, the product keeps 30 s.
var keptBrowserHandshakeTimeout = 30 * time.Second

func browserPaths(cwd string) (string, string) {
	hash := sha256.Sum256([]byte(strings.ToLower(filepath.Clean(cwd))))
	root := filepath.Join(os.TempDir(), "agentb-browser", hex.EncodeToString(hash[:8]))
	return filepath.Join(root, "state.json"), filepath.Join(root, "profile")
}

// startKeptBrowser opens the browser whose profile AgentB keeps, on a private pipe.
func startKeptBrowser(statePath, profile, cwd string) (browserState, *browserPipe, error) {
	var state browserState
	prior, _ := readBrowserState(statePath)
	if prior.Created != 0 && processRunning(prior.PID, prior.Created) {
		stopBrowser(statePath, profile, prior, true)
	}
	if err := trimBrowserCache(statePath, profile, prior); err != nil {
		return state, nil, err
	}
	if err := os.MkdirAll(filepath.Dir(statePath), 0o700); err != nil {
		return state, nil, err
	}
	edge, err := findEdge()
	if err != nil {
		return state, nil, err
	}
	pid, pipe, err := startBrowserPiped(edge, profile, cwd)
	if err != nil {
		return state, nil, err
	}
	state = browserState{PID: pid, Created: processCreated(pid)}
	fail := func(err error) (browserState, *browserPipe, error) {
		pipe.Close()
		killBrowserProcess(pid)
		_ = os.Remove(statePath)
		return browserState{}, nil, err
	}
	if err := writeBrowserState(statePath, state); err != nil {
		return fail(err)
	}
	// a cold Edge start on a busy machine took more than 15 s (item 34v). A hosted
	// runner can also leave an alive browser silent past this deadline while every
	// fresh instance answers (the kept-browser fault of 2026-12-31); in that shown
	// state - no answer, process alive, no failure class - start one more instance
	// once. A browser that exits, reports a class or answers never restarts, so a
	// genuinely broken one still fails here on its first attempt.
	for attempt := 1; ; attempt++ {
		ctx, cancel := context.WithTimeout(context.Background(), keptBrowserHandshakeTimeout)
		_, err := pipe.call(ctx, "", "Browser.getVersion", nil)
		cancel()
		if err == nil {
			break
		}
		reason := ""
		if pipe.startupFailure != nil {
			reason = pipe.startupFailure()
		}
		if reason != "" {
			return fail(errors.New(reason))
		}
		silent := errors.Is(err, context.DeadlineExceeded) && processRunning(pid, state.Created)
		if silent && attempt == 1 {
			log.Printf("kept browser did not answer within 30 s; starting one more instance")
			pipe.Close()
			killBrowserProcess(pid)
			for deadline := time.Now().Add(5 * time.Second); processRunning(pid, state.Created); time.Sleep(100 * time.Millisecond) {
				if time.Now().After(deadline) {
					return fail(errors.New("Browser did not answer and would not exit when restarted"))
				}
			}
			nextPID, nextPipe, err := startBrowserPiped(edge, profile, cwd)
			if err != nil {
				_ = os.Remove(statePath)
				return browserState{}, nil, err
			}
			pid, pipe = nextPID, nextPipe
			state = browserState{PID: pid, Created: processCreated(pid)}
			if err := writeBrowserState(statePath, state); err != nil {
				return fail(err)
			}
			continue
		}
		if silent {
			return fail(errors.New("Browser did not answer on its debugging pipe within 30 s and was still alive after one restart"))
		}
		return fail(fmt.Errorf("Browser did not answer on its debugging pipe: %w", err))
	}
	if startsHelpers {
		watchPID, err := startBrowserDetached(os.Args[0], []string{"browser", "watch-owned", statePath, strconv.Itoa(os.Getpid()), strconv.FormatInt(processCreated(os.Getpid()), 10)}, cwd)
		if err != nil {
			return fail(fmt.Errorf("browser owner watcher: %w", err))
		}
		state.WatcherPID, state.WatcherCreated = watchPID, processCreated(watchPID)
		if err := writeBrowserState(statePath, state); err != nil {
			return fail(err)
		}
	}
	return state, pipe, nil
}

func startBrowser(statePath, profile, cwd string) error {
	if startsHelpers && runtime.GOOS == "windows" {
		watcher, err := startBrowserDetached(os.Args[0], []string{"browser", "serve-workspace"}, cwd)
		if err != nil {
			return fmt.Errorf("start browser workspace owner: %w", err)
		}
		created := processCreated(watcher)
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		for ctx.Err() == nil && processRunning(watcher, created) {
			state, err := readBrowserState(statePath)
			if err == nil && state.WatcherPID == watcher && state.WatcherCreated == created {
				if _, err := browserPageURL(ctx, state.Port); err == nil {
					return nil
				}
			}
			time.Sleep(100 * time.Millisecond)
		}
		if processRunning(watcher, created) {
			killBrowserProcess(watcher)
		}
		return errors.New("browser workspace owner did not open its endpoint")
	}
	_, err := openWorkspaceBrowser(statePath, profile, cwd, false)
	return err
}

func serveWorkspaceBrowser(statePath, profile, cwd string) error {
	closeTree, err := openWorkspaceBrowser(statePath, profile, cwd, true)
	if err != nil {
		return err
	}
	defer closeTree()
	browserWatch(statePath, closeTree)
	return nil
}

func openWorkspaceBrowser(statePath, profile, cwd string, owned bool) (func(), error) {
	prior, _ := readBrowserState(statePath)
	if prior.Created != 0 && processRunning(prior.PID, prior.Created) {
		stopBrowser(statePath, profile, prior)
	}
	if err := os.MkdirAll(filepath.Dir(statePath), 0o700); err != nil {
		return nil, err
	}
	if err := os.RemoveAll(profile); err != nil {
		return nil, err
	}
	edge, err := findEdge()
	if err != nil {
		return nil, err
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	port := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()
	args := browserLaunchArgs(port, profile)
	var pid int
	var closeTree func()
	if runtime.GOOS == "windows" {
		pid, closeTree, err = startBrowserOwned(edge, args, cwd)
	} else {
		pid, err = startBrowserDetached(edge, args, cwd)
		closeTree = func() { killBrowserProcess(pid) }
	}
	if err != nil {
		return nil, err
	}
	state := browserState{PID: pid, Port: port, Created: processCreated(pid)}
	if owned {
		state.WatcherPID, state.WatcherCreated = os.Getpid(), processCreated(os.Getpid())
	}
	if err := writeBrowserState(statePath, state); err != nil {
		closeTree()
		return nil, err
	}
	// a cold Edge start on a busy machine took more than 15 s (item 34v).
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		_, err = browserPageURL(ctx, port)
		cancel()
		if err == nil {
			if startsHelpers && !owned {
				if _, err := startBrowserDetached(os.Args[0], []string{"browser", "watch", statePath}, cwd); err != nil {
					closeTree()
					return nil, fmt.Errorf("start browser idle watcher: %w", err)
				}
			}
			return closeTree, nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	closeTree()
	return nil, errors.New("Browser did not open its debugging endpoint")
}

func browserWatch(statePath string, stop func()) {
	original, err := readBrowserState(statePath)
	if err != nil {
		return
	}
	var owner int
	var ownerCreated int64
	if value := os.Getenv(browserOwnerEnv); value != "" {
		if _, err := fmt.Sscanf(value, "%d:%d", &owner, &ownerCreated); err != nil {
			log.Printf("workspace browser owner identity: %v", err)
			owner = 0
		}
	}
	for {
		info, err := os.Stat(statePath)
		if err != nil {
			return
		}
		state, err := readBrowserState(statePath)
		if err != nil || state != original {
			return
		}
		running := processRunning(state.PID, state.Created)
		ownerEnded := owner > 0 && ownerCreated > 0 && !processRunning(owner, ownerCreated)
		if !running || ownerEnded || time.Since(info.ModTime()) >= browserIdle {
			if stop != nil {
				stop()
			} else if running {
				killBrowserProcess(state.PID)
			}
			if err := os.Remove(statePath); err != nil && !errors.Is(err, os.ErrNotExist) {
				log.Printf("remove workspace browser state: %v", err)
			}
			if err := os.RemoveAll(filepath.Join(filepath.Dir(statePath), "profile")); err != nil {
				log.Printf("remove workspace browser profile: %v", err)
			}
			return
		}
		time.Sleep(5 * time.Second)
	}
}

func readBrowserState(path string) (browserState, error) {
	var state browserState
	data, err := os.ReadFile(path)
	if err != nil {
		return state, err
	}
	err = json.Unmarshal(data, &state)
	if state.PID <= 0 || state.Port < 0 {
		return state, errors.New("invalid browser state")
	}
	return state, err
}

// findEdge is a variable so the never-answers test can inject its own silent browser; the
// product value is unchanged.
var findEdge = func() (string, error) { return hostplatform.FindBrowser() }

func browserPageURL(ctx context.Context, port int) (string, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/json/list", port), nil)
	response, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	var pages []struct {
		Type      string `json:"type"`
		URL       string `json:"url"`
		WebSocket string `json:"webSocketDebuggerUrl"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&pages); err != nil {
		return "", err
	}
	for _, page := range pages {
		// about a second after it starts Edge lists a dialog of its own first, and its pages refuse what is written to them
		if page.Type == "page" && page.WebSocket != "" && !strings.HasPrefix(page.URL, "edge://") && !strings.HasPrefix(page.URL, "chrome://") {
			return page.WebSocket, nil
		}
	}
	return "", errors.New("Edge exposed no page")
}

func connectBrowser(ctx context.Context, port int) (*browserSocket, error) {
	address, err := browserPageURL(ctx, port)
	if err != nil {
		return nil, err
	}
	return connectBrowserPage(ctx, address)
}

func connectBrowserPage(ctx context.Context, address string) (*browserSocket, error) {
	u, err := url.Parse(address)
	if err != nil {
		return nil, err
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", u.Host)
	if err != nil {
		return nil, err
	}
	keyBytes := make([]byte, 16)
	_, _ = rand.Read(keyBytes)
	key := base64.StdEncoding.EncodeToString(keyBytes)
	fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n\r\n", u.RequestURI(), u.Host, key)
	reader := bufio.NewReader(conn)
	response, err := http.ReadResponse(reader, &http.Request{Method: http.MethodGet})
	if err != nil {
		conn.Close()
		return nil, err
	}
	if response.StatusCode != http.StatusSwitchingProtocols {
		conn.Close()
		return nil, fmt.Errorf("debug websocket returned %s", response.Status)
	}
	return &browserSocket{Conn: conn, reader: reader}, nil
}

func (s *browserSocket) call(ctx context.Context, method string, params map[string]any) (map[string]any, error) {
	s.id++
	request, _ := json.Marshal(map[string]any{"id": s.id, "method": method, "params": params})
	if deadline, ok := ctx.Deadline(); ok {
		_ = s.SetDeadline(deadline)
	}
	if err := s.writeFrame(1, request); err != nil {
		return nil, err
	}
	for {
		payload, opcode, err := s.readFrame()
		if err != nil {
			return nil, err
		}
		if opcode == 9 {
			_ = s.writeFrame(10, payload)
			continue
		}
		if opcode != 1 {
			continue
		}
		var response map[string]any
		if json.Unmarshal(payload, &response) != nil || int(numberValue(response["id"])) != s.id {
			continue
		}
		if failure, ok := response["error"].(map[string]any); ok {
			return nil, fmt.Errorf("%v", failure["message"])
		}
		result, _ := response["result"].(map[string]any)
		return result, nil
	}
}

func (s *browserSocket) writeFrame(opcode byte, payload []byte) error {
	header := []byte{0x80 | opcode}
	length := len(payload)
	switch {
	case length < 126:
		header = append(header, 0x80|byte(length))
	case length <= 65535:
		header = append(header, 0x80|126, byte(length>>8), byte(length))
	default:
		header = append(header, 0x80|127, 0, 0, 0, 0, byte(uint64(length)>>24), byte(uint64(length)>>16), byte(uint64(length)>>8), byte(length))
	}
	mask := make([]byte, 4)
	_, _ = rand.Read(mask)
	header = append(header, mask...)
	masked := make([]byte, length)
	for i := range payload {
		masked[i] = payload[i] ^ mask[i%4]
	}
	_, err := s.Write(append(header, masked...))
	return err
}

func (s *browserSocket) readFrame() ([]byte, byte, error) {
	first, err := s.reader.ReadByte()
	if err != nil {
		return nil, 0, err
	}
	second, err := s.reader.ReadByte()
	if err != nil {
		return nil, 0, err
	}
	length := uint64(second & 0x7f)
	if length == 126 {
		var value uint16
		if err := binary.Read(s.reader, binary.BigEndian, &value); err != nil {
			return nil, 0, err
		}
		length = uint64(value)
	}
	if length == 127 {
		if err := binary.Read(s.reader, binary.BigEndian, &length); err != nil {
			return nil, 0, err
		}
	}
	if length > 16<<20 {
		return nil, 0, errors.New("browser response exceeds 16 MiB")
	}
	payload := make([]byte, int(length))
	_, err = io.ReadFull(s.reader, payload)
	return payload, first & 0x0f, err
}

type browserPage interface {
	call(ctx context.Context, method string, params map[string]any) (map[string]any, error)
}

func browserEval(ctx context.Context, socket browserPage, expression string) (any, error) {
	result, err := socket.call(ctx, "Runtime.evaluate", map[string]any{"expression": expression, "returnByValue": true, "awaitPromise": true})
	if err != nil {
		return nil, err
	}
	remote, _ := result["result"].(map[string]any)
	if description, _ := remote["description"].(string); remote["subtype"] == "error" || strings.Contains(description, "Error") {
		return nil, errors.New(description)
	}
	return remote["value"], nil
}

func renderPicturePNG(ctx context.Context, svg string, width, height int) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	root, err := os.MkdirTemp("", "agentb-picture-")
	if err != nil {
		return nil, err
	}
	if filepath.Dir(root) != filepath.Clean(os.TempDir()) {
		return nil, errors.New("picture cache is outside the temporary directory")
	}
	defer os.RemoveAll(root)
	edge, err := findEdge()
	if err != nil {
		return nil, err
	}
	profile := filepath.Join(root, "profile")
	pid, pipe, err := startBrowserPiped(edge, profile, root)
	if err != nil {
		return nil, err
	}
	defer func() {
		pipe.Close()
		if runtime.GOOS != "windows" {
			killBrowserProcess(pid)
		}
	}()
	socket, err := pipe.openTab(ctx)
	if err != nil {
		return nil, err
	}
	defer socket.Close()
	if _, err = socket.call(ctx, "Emulation.setDeviceMetricsOverride", map[string]any{"width": width, "height": height, "deviceScaleFactor": 1, "mobile": false}); err != nil {
		return nil, err
	}
	if _, err = socket.call(ctx, "Emulation.setDefaultBackgroundColorOverride", map[string]any{"color": map[string]int{"r": 0, "g": 0, "b": 0, "a": 0}}); err != nil {
		return nil, err
	}
	html := `<!doctype html><meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'"><style>html,body{margin:0;overflow:hidden}body>svg{display:block;width:100vw;height:100vh}</style>` + svg
	js, _ := json.Marshal(html)
	if _, err = browserEval(ctx, socket, `document.open();document.write(`+string(js)+`);document.close();document.fonts.ready.then(()=>true)`); err != nil {
		return nil, err
	}
	result, err := socket.call(ctx, "Page.captureScreenshot", map[string]any{"format": "png", "captureBeyondViewport": false})
	if err != nil {
		return nil, err
	}
	return base64.StdEncoding.DecodeString(fmt.Sprint(result["data"]))
}

func pageFacts(ctx context.Context, socket *browserSocket) (string, error) {
	value, err := browserEval(ctx, socket, `({title:document.title,address:location.href})`)
	if err != nil {
		return "", err
	}
	object, _ := value.(map[string]any)
	return fmt.Sprintf("title=%q address=%s", object["title"], object["address"]), nil
}

func targetScript(target, action, value string) string {
	t, _ := json.Marshal(target)
	v, _ := json.Marshal(value)
	return fmt.Sprintf(`(()=>{const q=%s;let e=null;try{e=document.querySelector(q)}catch{}if(!e)e=[...document.querySelectorAll('body *')].find(x=>(x.innerText||'').trim()===q)||[...document.querySelectorAll('body *')].find(x=>(x.innerText||'').includes(q));if(!e)throw new Error('target not found: '+q);%s;return {acted:(e.tagName.toLowerCase()+(e.id?'#'+e.id:'')),title:document.title,address:location.href}})()`, t, strings.ReplaceAll(action, "$VALUE", string(v)))
}

func browserVerb(ctx context.Context, socket *browserSocket, cwd string, args []string) error {
	verb := args[0]
	switch verb {
	case "nav":
		if len(args) != 2 {
			return errors.New(browserUsage())
		}
		u, err := url.Parse(args[1])
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
			return errors.New("nav requires an http or https address")
		}
		if _, err = socket.call(ctx, "Page.navigate", map[string]any{"url": u.String()}); err != nil {
			return err
		}
		for {
			value, _ := browserEval(ctx, socket, `document.readyState`)
			if value == "complete" {
				break
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(50 * time.Millisecond):
			}
		}
		facts, err := pageFacts(ctx, socket)
		if err == nil {
			fmt.Println("navigated — " + facts)
		}
		return err
	case "eval":
		if len(args) < 2 {
			return errors.New(browserUsage())
		}
		value, err := browserEval(ctx, socket, strings.Join(args[1:], " "))
		if err != nil {
			return err
		}
		encoded, _ := json.Marshal(value)
		fmt.Println(string(encoded))
		return nil
	case "text":
		value, err := browserEval(ctx, socket, `document.body?document.body.innerText:""`)
		if err != nil {
			return err
		}
		text := fmt.Sprint(value)
		if len(text) > 65536 {
			text = text[:65536] + "\n[cut to 65,536 bytes]"
		}
		fmt.Println(text)
		return nil
	case "screenshot":
		result, err := socket.call(ctx, "Page.captureScreenshot", map[string]any{"format": "png", "captureBeyondViewport": false})
		if err != nil {
			return err
		}
		data, err := base64.StdEncoding.DecodeString(fmt.Sprint(result["data"]))
		if err != nil {
			return err
		}
		directory := filepath.Join(cwd, "screenshots")
		if err := os.MkdirAll(directory, 0o700); err != nil {
			return err
		}
		name := filepath.Join(directory, "browser-"+time.Now().UTC().Format("20060102-150405.000")+".png")
		if err := os.WriteFile(name, data, 0o600); err != nil {
			return err
		}
		relative, _ := filepath.Rel(cwd, name)
		fmt.Println("browser screenshot: " + filepath.ToSlash(relative))
		return nil
	case "click", "pick":
		if len(args) < 2 {
			return errors.New(browserUsage())
		}
		value, err := browserEval(ctx, socket, targetScript(strings.Join(args[1:], " "), `e.click()`, ""))
		if err != nil {
			return err
		}
		object, _ := value.(map[string]any)
		fmt.Printf("acted on %s — title=%q address=%s\n", object["acted"], object["title"], object["address"])
		return nil
	case "fill":
		if len(args) != 3 {
			return errors.New(browserUsage())
		}
		value, err := browserEval(ctx, socket, targetScript(args[1], `e.focus();e.value=$VALUE;e.dispatchEvent(new Event('input',{bubbles:true}));e.dispatchEvent(new Event('change',{bubbles:true}))`, args[2]))
		if err != nil {
			return err
		}
		object, _ := value.(map[string]any)
		fmt.Printf("acted on %s — title=%q address=%s\n", object["acted"], object["title"], object["address"])
		return nil
	case "press":
		if len(args) != 2 {
			return errors.New(browserUsage())
		}
		for _, kind := range []string{"keyDown", "keyUp"} {
			if _, err := socket.call(ctx, "Input.dispatchKeyEvent", map[string]any{"type": kind, "key": args[1], "code": args[1]}); err != nil {
				return err
			}
		}
		facts, err := pageFacts(ctx, socket)
		if err == nil {
			fmt.Printf("pressed %s — %s\n", args[1], facts)
		}
		return err
	case "wait":
		if len(args) < 2 {
			return errors.New(browserUsage())
		}
		target := strings.Join(args[1:], " ")
		if ms, err := strconv.Atoi(target); err == nil {
			if ms < 0 || ms > 60000 {
				return errors.New("wait milliseconds must be from 0 to 60000")
			}
			time.Sleep(time.Duration(ms) * time.Millisecond)
		} else {
			deadline := time.Now().Add(60 * time.Second)
			for {
				found, _ := browserEval(ctx, socket, targetScript(target, ``, ""))
				if found != nil {
					break
				}
				if time.Now().After(deadline) {
					return errors.New("wait target timed out")
				}
				time.Sleep(100 * time.Millisecond)
			}
		}
		facts, err := pageFacts(ctx, socket)
		if err == nil {
			fmt.Printf("waited for %s — %s\n", target, facts)
		}
		return err
	default:
		return errors.New(browserUsage())
	}
}

func numberValue(value any) float64 { number, _ := value.(float64); return number }

type keptBrowser struct {
	mu         sync.Mutex
	root       string
	state      browserState
	pipe       *browserPipe
	active     int
	generation uint64
	timer      *time.Timer
	closed     bool
	release    bool
}

func (b *keptBrowser) paths() (string, string) {
	root := filepath.Join(b.root, "browser")
	return filepath.Join(root, "state.json"), filepath.Join(root, "profile")
}
func (b *keptBrowser) stopLocked() {
	b.generation++
	if b.timer != nil {
		b.timer.Stop()
		b.timer = nil
	}
	statePath, profile := b.paths()
	if b.pipe != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_, _ = b.pipe.call(ctx, "", "Browser.close", nil)
		cancel()
		b.pipe.Close()
		b.pipe = nil
	}
	if b.state.PID != 0 {
		stopBrowser(statePath, profile, b.state, true)
	}
	if err := trimBrowserCache(statePath, profile, b.state); err != nil {
		log.Printf("browser cache cleanup: %v", err)
	}
	if !processRunning(b.state.PID, b.state.Created) {
		b.state = browserState{}
	}
}

func trimBrowserCache(statePath, profile string, state browserState) error {
	prior, _ := readBrowserState(statePath)
	if processRunning(state.PID, state.Created) || processRunning(prior.PID, prior.Created) {
		return errors.New("browser is still running")
	}
	folders := []string{"Default/Cache", "Default/Code Cache", "Default/GPUCache"}
	var size int64
	for _, name := range folders {
		err := filepath.Walk(filepath.Join(profile, filepath.FromSlash(name)), func(_ string, info os.FileInfo, err error) error {
			if os.IsNotExist(err) {
				return nil
			}
			if err != nil {
				return err
			}
			if !info.IsDir() {
				size += info.Size()
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	if size > 256<<20 {
		for _, name := range folders {
			if err := os.RemoveAll(filepath.Join(profile, filepath.FromSlash(name))); err != nil {
				return err
			}
		}
	}
	return nil
}
func (b *keptBrowser) Close() { b.mu.Lock(); defer b.mu.Unlock(); b.closed = true; b.stopLocked() }

func (b *keptBrowser) releaseAfterRun() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.pipe == nil || b.closed {
		return
	}
	if b.active != 0 {
		b.release = true
		return
	}
	b.stopLocked()
}
func (b *keptBrowser) Data(clear bool) (int64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	_, profile := b.paths()
	if clear {
		b.stopLocked()
		if err := os.RemoveAll(profile); err != nil {
			return 0, err
		}
		return 0, nil
	}
	var size int64
	err := filepath.Walk(profile, func(_ string, info os.FileInfo, err error) error {
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if !info.IsDir() {
			size += info.Size()
		}
		return nil
	})
	return size, err
}
func (b *keptBrowser) SetRoot(root string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.active != 0 {
		return errors.New("browser fetch is still active")
	}
	b.stopLocked()
	b.root = root
	return nil
}
func (b *keptBrowser) idle(generation uint64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.active == 0 && b.generation == generation {
		b.stopLocked()
	}
}
func (b *keptBrowser) Fetch(ctx context.Context, address string) (string, error) {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return "", errors.New("browser is closed")
	}
	if b.pipe == nil || b.pipe.isClosed() || !processRunning(b.state.PID, b.state.Created) {
		if b.pipe != nil {
			b.pipe.Close()
		}
		statePath, profile := b.paths()
		var err error
		if b.state, b.pipe, err = startKeptBrowser(statePath, profile, b.root); err != nil {
			b.mu.Unlock()
			return "", err
		}
	}
	pipe := b.pipe
	b.active++
	b.generation++
	if b.timer != nil {
		b.timer.Stop()
	}
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.active--
		if b.active == 0 && !b.closed {
			if b.release {
				b.release = false
				b.stopLocked()
				return
			}
			generation := b.generation
			b.timer = time.AfterFunc(browserIdle, func() { b.idle(generation) })
		}
	}()
	socket, err := pipe.openTab(ctx)
	if err != nil {
		return "", err
	}
	defer socket.Close()
	if _, err = socket.call(ctx, "Page.navigate", map[string]any{"url": address}); err != nil {
		return "", err
	}
	// The tab opens on about:blank, which is already "complete"; right after
	// Page.navigate the check can still see that page, so wait until the
	// navigation has left it AND the new document is complete (item 34v).
	for {
		value, err := browserEval(ctx, socket, `location.href === "about:blank" ? "blank" : document.readyState`)
		if err != nil {
			return "", err
		}
		if value == "complete" {
			break
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	value, err := browserEval(ctx, socket, `document.body?document.body.innerText.slice(0,65537):""`)
	if err != nil {
		return "", err
	}
	text := fmt.Sprint(value)
	if len(text) > 65536 {
		text = text[:65536] + "\n[cut to 65,536 bytes]"
	}
	return text + "\n", nil
}

func browserWatchOwner(statePath string, owner int, created int64) {
	original, err := readBrowserState(statePath)
	if err != nil {
		return
	}
	for {
		current, err := readBrowserState(statePath)
		if err != nil || current.PID != original.PID || current.Created != original.Created || current.Port != original.Port {
			return
		}
		if _, err := os.Stat(statePath); err != nil {
			return
		}
		if !processRunning(owner, created) {
			if state, err := readBrowserState(statePath); err == nil {
				stopBrowser(statePath, filepath.Join(filepath.Dir(statePath), "profile"), state, true)
			}
			return
		}
		time.Sleep(time.Second)
	}
}

func browserLaunchArgs(port int, profile string) []string {
	return []string{"--headless=new", "--disable-gpu", "--no-first-run", "--no-default-browser-check", "--remote-debugging-port=" + strconv.Itoa(port), "--remote-debugging-address=127.0.0.1", "--user-data-dir=" + profile, "--window-size=1280,800", "--disk-cache-size=67108864", "--media-cache-size=16777216", "about:blank"}
}

// keptBrowserArgs opens no port. The kept profile needs website cookies, with no
// Edge sync confirmation page.
func keptBrowserArgs(pipes, profile string) []string {
	args := []string{"--headless=new", "--disable-gpu", "--no-first-run", "--no-default-browser-check", "--remote-debugging-pipe", "--user-data-dir=" + profile, "--window-size=1280,800", "--disk-cache-size=67108864", "--media-cache-size=16777216", "--disable-sync", "about:blank"}
	if pipes != "" {
		args = append([]string{"--remote-debugging-io-pipes=" + pipes}, args...)
	}
	return args
}

func removeLegacyBrowserProfiles(dataRoot, legacyRoot string) error {
	marker := filepath.Join(dataRoot, "browser-profile-v1")
	if _, err := os.Stat(marker); err == nil {
		return nil
	}
	entries, err := os.ReadDir(legacyRoot)
	if err != nil && !os.IsNotExist(err) {
		return errors.New("old browser profiles could not be inspected")
	}
	for _, entry := range entries {
		if !entry.IsDir() || len(entry.Name()) != 16 {
			continue
		}
		if _, err := hex.DecodeString(entry.Name()); err != nil {
			continue
		}
		candidate := filepath.Join(legacyRoot, entry.Name())
		root, err := filepath.EvalSymlinks(legacyRoot)
		if err != nil {
			return errors.New("old browser profiles could not be inspected")
		}
		real, err := filepath.EvalSymlinks(candidate)
		if err != nil || !strings.EqualFold(filepath.Clean(real), filepath.Join(root, entry.Name())) {
			return errors.New("old browser profile has an unexpected filesystem link")
		}
		if state, err := readBrowserState(filepath.Join(candidate, "state.json")); err == nil && processRunning(state.PID, state.Created) {
			return errors.New("an old browser is still running; cleanup will retry at next startup")
		}
		if err := os.RemoveAll(candidate); err != nil {
			return errors.New("old browser profile could not be removed")
		}
	}
	return os.WriteFile(marker, []byte("1\n"), 0600)
}

func writeBrowserState(path string, state browserState) error {
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	temporary := path + ".tmp"
	if err = os.WriteFile(temporary, data, 0600); err != nil {
		return err
	}
	if err = os.Rename(temporary, path); err != nil {
		_ = os.Remove(temporary)
	}
	return err
}
