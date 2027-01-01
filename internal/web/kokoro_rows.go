package web

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"harness/internal/kokoro"
	"harness/internal/modelinstall"
)

const rowsURL = "https://huggingface.co/hexgrad/Kokoro-82M/resolve/f3ff3571791e39611d31c381e3a41a3af07b4987/voices/"

var voiceRows = []modelinstall.Artifact{
	{Name: "af_bella.pt", URL: rowsURL + "af_bella.pt", Bytes: 523425, SHA256: "8cb64e02fcc8de0327a8e13817e49c76c945ecf0052ceac97d3081480e8e48d6"},
	{Name: "af_heart.pt", URL: rowsURL + "af_heart.pt", Bytes: 523425, SHA256: "0ab5709b8ffab19bfd849cd11d98f75b60af7733253ad0d67b12382a102cb4ff"},
	{Name: "am_adam.pt", URL: rowsURL + "am_adam.pt", Bytes: 523420, SHA256: "ced7e284aba12472891be1da3ab34db84cc05cc02b5889535796dbf2d8b0cb34"},
}

func rowsPresent(path string, a modelinstall.Artifact) bool {
	info, err := os.Stat(path)
	if err != nil || info.Size() != a.Bytes {
		return false
	}
	raw, err := os.ReadFile(path)
	return err == nil && fmt.Sprintf("%x", sha256.Sum256(raw)) == a.SHA256
}

func voiceClient() *http.Client {
	return &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if req.URL.Scheme != "https" || len(via) >= 10 {
			return errors.New("voice pack redirect refused")
		}
		return nil
	}}
}

// Called at startup, after pack installation, on warm and on use. Only the three small style archives are
// fetched. A missing network connection leaves the previous engine usable.
func (p *kokoroPack) prepare(root string, warm bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if warm {
		p.wantReader = true
	}
	if p.closed || p.reader != nil || p.upgrading != nil || p.pending != nil || time.Now().Before(p.retryAt) || kokoroSize(root) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	done := make(chan struct{})
	p.upgrading, p.cancelUpgrade = done, cancel
	go func() {
		defer cancel()
		voices := filepath.Join(root, "voices")
		var reader *kokoro.Reader
		failure := ""
		for _, a := range voiceRows {
			path := filepath.Join(voices, a.Name)
			if rowsPresent(path, a) {
				continue
			}
			p.mu.Lock()
			if !p.updatingRows {
				p.downloaded.Store(0)
				p.updatingRows = true
			}
			p.mu.Unlock()
			if err := modelinstall.DownloadArtifact(ctx, voiceClient(), true, a, path, func(n int64) { p.downloaded.Add(n) }); err != nil {
				failure = "Voice update failed (" + modelinstall.ArtifactFailure(err) + ")."
				break
			}
		}
		p.mu.Lock()
		p.updatingRows = false
		if failure == "" && ctx.Err() == nil && p.wantReader && !p.closed {
			p.mu.Unlock()
			var err error
			reader, err = kokoro.New(root, kokoroRuntime, voices)
			if err != nil {
				failure = "Could not open the updated voice pack."
			}
			p.mu.Lock()
		}
		defer p.mu.Unlock()
		if p.closed || ctx.Err() != nil {
			if reader != nil {
				reader.Close()
			}
		} else if failure == "" {
			p.reader = reader
			p.failure = ""
			if !p.speaking.Load() {
				p.stopEngine()
			}
		} else {
			p.failure = failure
			p.retryAt = time.Now().Add(time.Minute)
		}
		p.upgrading, p.cancelUpgrade = nil, nil
		close(done)
	}()
}

// Speaking excludes removal. Release the pack lock during inference and
// response writes so settings remain responsive and shutdown can cancel.
func (p *kokoroPack) read(ctx context.Context, w http.ResponseWriter, text, end, voice string) bool {
	p.mu.Lock()
	reader := p.reader
	if reader == nil {
		p.mu.Unlock()
		return false
	}
	p.stopEngine()
	p.readers.Add(1)
	p.mu.Unlock()
	wav, err := reader.WAV(ctx, text, end, voice, kokoroMaxAudio)
	p.readers.Done()
	if ctx.Err() != nil {
		return true
	}
	if err != nil {
		p.mu.Lock()
		if errors.Is(err, kokoro.ErrCapacity) {
			p.failure = "Kokoro audio exceeded the model duration."
		} else {
			p.failure = "Kokoro could not render the voice."
		}
		p.mu.Unlock()
		http.Error(w, "Could not render Kokoro speech. Check the voice pack in Settings.", 502)
		return true
	}
	w.Header().Set("Content-Type", "audio/wav")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(wav)
	return true
}
