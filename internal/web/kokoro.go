package web

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"harness/internal/kokoro"
	"harness/internal/modelinstall"
	"harness/internal/quietproc"
)

const kokoroModelURL = "https://huggingface.co/soniqo/Kokoro-82M-ONNX/resolve/a49a07fb772d5281a42570e8645bf238f7f73bf2/"
const kokoroMaxAudio = 16 << 20

var kokoroRuntime, kokoroExecutable, kokoroRuntimeAsset = speechRuntime(runtime.GOOS, runtime.GOARCH)

func speechRuntime(osName, arch string) (string, string, modelinstall.Artifact) {
	name, executable, archive, size, digest := "speech-0.0.14-windows-x64", "speech-server.exe", "runtime.zip", int64(5889929), "cd28e290c9f3e9be1e44d1267a226dc520ece45676e2fffe27cf82a1d36f48c1"
	suffix := ".zip"
	if osName == "linux" {
		name, executable, archive, suffix = "speech-0.0.14-linux-"+arch, "speech-server", "runtime.tar.gz", ".tar.gz"
		switch arch {
		case "amd64":
			size, digest = 9849706, "6cf0b0dc9a7c2bdd924d6ef11b2db1e94128f4434c45e376c6a6908e82295949"
		case "arm64":
			size, digest = 5921508, "e9cbe93b0981f2a15465085f8625d5858fc030b6908668c2f9985357c105a5e4"
		default:
			return "", "", modelinstall.Artifact{}
		}
	} else if osName != "windows" || arch != "amd64" {
		return "", "", modelinstall.Artifact{}
	}
	return name, executable, modelinstall.Artifact{Name: archive, URL: "https://github.com/soniqo/speech-core/releases/download/v0.0.14/" + name + suffix, SHA256: digest, Bytes: size}
}

var kokoroAssets = []modelinstall.Artifact{
	kokoroRuntimeAsset,
	{Name: "kokoro-e2e.onnx", URL: kokoroModelURL + "kokoro-e2e.onnx", SHA256: "e2cc97637ae49e7322d8b2eecd35f80a66b184463f302d5a9e02f543d086075a", Bytes: 3643581},
	{Name: "kokoro-e2e.onnx.data", URL: kokoroModelURL + "kokoro-e2e.onnx.data", SHA256: "ca3c8597908bb706b225f4bdc138343928fef0dcc3509362b18d0416790a1eba", Bytes: 162013184},
	{Name: "us_gold.json", URL: kokoroModelURL + "us_gold.json", SHA256: "dc414872a49a28ae6c141463d502fd945f3b2fde040484fdc47d00cc4612686f", Bytes: 3000469},
	{Name: "us_silver.json", URL: kokoroModelURL + "us_silver.json", SHA256: "de8f67be911bb6c659187b4a65fd966b6a30e56350e0f790d763210b053ac475", Bytes: 3099517},
	{Name: "vocab_index.json", URL: kokoroModelURL + "vocab_index.json", SHA256: "dd8fb80ef6a51c0b92425b15dcaa77d98f09ab4a39b5b350f59beb62e0b3c442", Bytes: 1822},
	{Name: "voices/af_heart.bin", URL: kokoroModelURL + "voices/af_heart.bin", SHA256: "3bc1d7444ad012b5c78f3fe7546e7bfcc505a487debf24c799cf97ecf34dc191", Bytes: 1024},
	{Name: "voices/af_bella.bin", URL: kokoroModelURL + "voices/af_bella.bin", SHA256: "e863f4d0666b6da354315d02203b2f9e8acc83c3bacfa4077c7a271725b0fd33", Bytes: 1024},
	{Name: "voices/am_adam.bin", URL: kokoroModelURL + "voices/am_adam.bin", SHA256: "45d074f71795d68bd04127f20f6463f683cd9c0bf28ba4e50c807342fde311e9", Bytes: 1024},
}

type kokoroPack struct {
	mu                       sync.Mutex
	downloaded               atomic.Int64
	cancel                   context.CancelFunc
	pending                  chan struct{}
	engine                   *kokoroEngine
	failure                  string
	speaking                 atomic.Bool
	closed                   bool
	readers                  sync.WaitGroup
	reader                   *kokoro.Reader
	upgrading                chan struct{}
	cancelUpgrade            context.CancelFunc
	retryAt                  time.Time
	wantReader, updatingRows bool
}

type kokoroEngine struct {
	cmd      *exec.Cmd
	done     chan struct{}
	ready    chan struct{}
	url, key string
}

func (p *kokoroPack) stopEngine() {
	if p.engine != nil {
		_ = p.engine.cmd.Process.Kill()
		<-p.engine.done
		p.engine = nil
	}
}

func (p *kokoroPack) close() {
	p.mu.Lock()
	p.closed = true
	pending := p.pending
	upgrading := p.upgrading
	if upgrading != nil {
		p.cancelUpgrade()
	}
	if p.reader != nil {
		p.readers.Wait()
		p.reader.Close()
		p.reader = nil
	}
	if p.cancel != nil {
		p.cancel()
	}
	p.stopEngine()
	p.mu.Unlock()
	if upgrading != nil {
		<-upgrading
	}
	if pending != nil {
		<-pending
	}
}

func kokoroSize(root string) int64 {
	info, err := os.Stat(filepath.Join(root, "size"))
	if err != nil || info.Size() > 16 {
		return 0
	}
	raw, err := os.ReadFile(filepath.Join(root, "size"))
	if err != nil {
		return 0
	}
	n, err := strconv.ParseInt(string(raw), 10, 64)
	if err != nil || n <= 0 {
		return 0
	}
	return n + int64(len(raw))
}

func installKokoro(ctx context.Context, root string, client *http.Client, assets []modelinstall.Artifact, progress func(int64)) (failure string) {
	stage := root + ".partial"
	if err := os.RemoveAll(stage); err != nil {
		return "Could not clear the unfinished voice download."
	}
	if err := os.Mkdir(stage, 0700); err != nil {
		return "Could not create the voice pack folder."
	}
	defer os.RemoveAll(stage)
	if err := os.Mkdir(filepath.Join(stage, "voices"), 0700); err != nil {
		return "Could not create the voices folder."
	}
	for _, asset := range assets {
		if err := modelinstall.DownloadArtifact(ctx, client, true, asset, filepath.Join(stage, asset.Name), progress); err != nil {
			return "Download failed for " + filepath.Base(asset.Name) + " (" + modelinstall.ArtifactFailure(err) + ")."
		}
	}
	archive := filepath.Join(stage, assets[0].Name)
	if _, err := modelinstall.ExtractRuntime(archive, stage, 48<<20); err != nil {
		return "Could not unpack the voice runtime."
	}
	if err := os.Remove(archive); err != nil {
		return "Could not finish unpacking the voice runtime."
	}
	var size int64
	err := filepath.Walk(stage, func(_ string, info os.FileInfo, err error) error {
		if err == nil && info.Mode().IsRegular() {
			size += info.Size()
		}
		return err
	})
	if err != nil || os.WriteFile(filepath.Join(stage, "size"), []byte(strconv.FormatInt(size, 10)), 0600) != nil || ctx.Err() != nil || os.Rename(stage, root) != nil {
		return "Could not finish installing the voice pack."
	}
	return ""
}

func (s *Server) kokoroRoot() string { return filepath.Join(s.roots.Data, "kokoro-v1") }

func (s *Server) kokoroHandler(w http.ResponseWriter, r *http.Request) {
	p, root := &s.kokoro, s.kokoroRoot()
	if kokoroRuntime == "" {
		writeJSON(w, 200, map[string]bool{"supported": false})
		return
	}
	if r.Method == http.MethodPost && r.URL.Query().Get("action") == "warm" {
		if strings.HasPrefix(s.ConfigSnapshot().Chat.ReadAloudVoice, "kokoro:") && kokoroSize(root) > 0 {
			p.prepare(root, true)
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		http.Error(w, "Voice pack closed.", http.StatusServiceUnavailable)
		return
	}
	size := kokoroSize(root)
	if size > 0 {
		for _, a := range voiceRows {
			if info, err := os.Stat(filepath.Join(root, "voices", a.Name)); err == nil {
				size += info.Size()
			}
		}
	}
	switch r.Method {
	case http.MethodGet:
	case http.MethodPost:
		if p.pending == nil && size == 0 {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
			done := make(chan struct{})
			p.cancel, p.pending, p.failure = cancel, done, ""
			p.downloaded.Store(0)
			go func() {
				client := voiceClient()
				failure := installKokoro(ctx, root, client, kokoroAssets, func(n int64) { p.downloaded.Add(n) })
				cancelled := errors.Is(ctx.Err(), context.Canceled)
				cancel()
				p.mu.Lock()
				if !cancelled {
					p.failure = failure
				}
				p.cancel, p.pending = nil, nil
				close(done)
				p.mu.Unlock()
				if !cancelled && failure == "" {
					p.prepare(root, false)
				}
			}()
		}
	case http.MethodDelete:
		if r.URL.Query().Get("action") == "cancel" {
			if p.cancel != nil {
				p.cancel()
			}
			if p.cancelUpgrade != nil {
				p.cancelUpgrade()
			}
		} else if p.speaking.Load() {
			writeJSON(w, 409, map[string]string{"error": "Stop playback before removing the voice pack."})
			return
		} else if p.upgrading != nil && !p.updatingRows {
			p.cancelUpgrade()
			writeJSON(w, 409, map[string]string{"error": "Voice pack is closing. Retry removal."})
			return
		} else if p.pending != nil || p.upgrading != nil {
			writeJSON(w, 409, map[string]string{"error": "Cancel the voice pack download before removing it."})
			return
		} else {
			p.stopEngine()
			if p.reader != nil {
				p.reader.Close()
				p.reader = nil
			}
			p.retryAt = time.Time{}
			p.wantReader = false
			if err := os.RemoveAll(root); err != nil {
				writeJSON(w, 500, map[string]string{"error": "Could not remove the voice pack."})
				return
			}
			size, p.failure = 0, ""
		}
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var total int64
	assets := kokoroAssets
	if p.updatingRows {
		assets = voiceRows
	}
	for _, asset := range assets {
		total += asset.Bytes
	}
	writeJSON(w, 200, map[string]any{"supported": true, "size": size, "total": total, "downloaded": p.downloaded.Load(), "active": p.pending != nil || p.updatingRows, "failure": p.failure})
}

func (p *kokoroPack) start(root string) (*kokoroEngine, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || kokoroSize(root) == 0 {
		return nil, errors.New("download Kokoro in Settings first")
	}
	if p.engine != nil {
		select {
		case <-p.engine.done:
			p.engine = nil
		default:
			return p.engine, nil
		}
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	port := strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)
	_ = listener.Close()
	engine := &kokoroEngine{done: make(chan struct{}), ready: make(chan struct{}), url: "http://127.0.0.1:" + port, key: newMutationToken()}
	bin := filepath.Join(root, kokoroRuntime, "bin")
	engine.cmd = quietproc.Quiet(exec.Command(filepath.Join(bin, kokoroExecutable), "--host", "127.0.0.1", "--port", port, "--model-dir", root))
	engine.cmd.Dir = bin
	threads := min(6, max(1, runtime.NumCPU()/2))
	engine.cmd.Env = append(os.Environ(), "SPEECH_SERVER_API_KEY="+engine.key, "SPEECH_CORE_KOKORO_ORT_THREADS="+strconv.Itoa(threads))
	stdout, err := engine.cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := engine.cmd.Start(); err != nil {
		_ = stdout.Close()
		return nil, err
	}
	closeJob, err := quietproc.BindLifetime(engine.cmd)
	if err != nil {
		_ = engine.cmd.Process.Kill()
		_ = engine.cmd.Wait()
		return nil, err
	}
	p.engine = engine
	go func() {
		defer closeJob()
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			if scanner.Text() == "speech-server listening on "+engine.url {
				close(engine.ready)
				break
			}
		}
		_, _ = io.Copy(io.Discard, stdout)
		_ = engine.cmd.Wait()
		close(engine.done)
	}()
	go func() {
		timer := time.NewTimer(35 * time.Second)
		defer timer.Stop()
		select {
		case <-engine.ready:
		case <-engine.done:
		case <-timer.C:
			_ = engine.cmd.Process.Kill()
		}
	}()
	return engine, nil
}

var kokoroClient = &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}

func (s *Server) kokoroSpeak(w http.ResponseWriter, r *http.Request) {
	if kokoroRuntime == "" {
		http.Error(w, "Kokoro is unavailable on this platform.", http.StatusNotFound)
		return
	}
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var input struct {
		Text, Voice, End string
		Following        []kokoro.Chunk
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&input) != nil || len(input.Text) > 4000 || strings.TrimSpace(input.Text) == "" {
		http.Error(w, "Kokoro reads up to 4,000 bytes at a time.", 400)
		return
	}
	switch input.Voice {
	case "af_heart", "af_bella", "am_adam":
	default:
		http.Error(w, "Choose a Kokoro voice in Settings.", 400)
		return
	}
	p := &s.kokoro
	if !p.speaking.CompareAndSwap(false, true) {
		http.Error(w, "Kokoro is already speaking.", 409)
		return
	}
	defer p.speaking.Store(false)
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	root := s.kokoroRoot()
	if kokoroSize(root) == 0 {
		http.Error(w, "Download Kokoro in Settings to use it.", http.StatusGone)
		return
	}
	p.prepare(root, true)
	if len(input.Following) > 0 && p.stream(r.Context(), w, input.Text, input.End, input.Voice, input.Following) {
		return
	}
	if p.read(ctx, w, input.Text, input.End, input.Voice) {
		return
	}
	engine, err := p.start(root)
	if err == nil {
		select {
		case <-engine.ready:
			err = kokoroAudio(ctx, w, engine, input.Text, input.Voice)
		case <-engine.done:
			err = errors.New("engine stopped")
		case <-ctx.Done():
			return
		}
	}
	if err != nil {
		if ctx.Err() != nil {
			p.mu.Lock()
			if p.engine == engine {
				p.stopEngine()
			}
			p.mu.Unlock()
		}
		http.Error(w, "Could not create Kokoro audio. Check the voice pack in Settings.", 502)
	}
}

func kokoroAudio(ctx context.Context, w http.ResponseWriter, engine *kokoroEngine, text, voice string) error {
	payload, _ := json.Marshal(map[string]string{"input": text, "voice": voice, "model": "kokoro", "response_format": "wav"})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, engine.url+"/v1/audio/speech", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+engine.key)
	res, err := kokoroClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return fmt.Errorf("speech runtime status %d", res.StatusCode)
	}
	audio, err := io.ReadAll(io.LimitReader(res.Body, kokoroMaxAudio+1))
	if err != nil || len(audio) < 44 || len(audio) > kokoroMaxAudio || string(audio[:4]) != "RIFF" {
		return errors.New("invalid voice audio")
	}
	w.Header().Set("Content-Type", "audio/wav")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(audio)
	return nil
}
