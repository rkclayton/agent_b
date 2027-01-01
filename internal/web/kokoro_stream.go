package web

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"runtime"

	"harness/internal/kokoro"
)

// Older packs and small machines keep the single WAV response. Clients
// advance one chunk on that response and submit the remainder normally.
func (p *kokoroPack) stream(ctx context.Context, w http.ResponseWriter, text, end, voice string, following []kokoro.Chunk) bool {
	workers := min(10, runtime.GOMAXPROCS(0)/2, int(speechMemory()/(640<<20)))
	if workers < 2 {
		return false
	}
	size := len(text)
	for _, chunk := range following {
		size += len(chunk.Text)
	}
	if size > 4000 {
		return false
	}
	p.mu.Lock()
	reader := p.reader
	if reader == nil {
		p.mu.Unlock()
		return false
	}
	p.stopEngine()
	p.readers.Add(1)
	p.mu.Unlock()
	defer p.readers.Done()
	chunks := append([]kokoro.Chunk{{Text: text, End: end}}, following...)
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
	encoder := json.NewEncoder(w)
	err := reader.Stream(ctx, chunks, voice, kokoroMaxAudio, workers, func(wav []byte) error {
		if err := encoder.Encode(struct {
			Audio []byte `json:"audio"`
		}{wav}); err != nil {
			return err
		}
		if flush, ok := w.(http.Flusher); ok {
			flush.Flush()
		}
		return nil
	})
	if err != nil && ctx.Err() == nil {
		log.Printf("Kokoro stream render or delivery failed: %T", err)
		if sendErr := encoder.Encode(map[string]string{"error": "Could not finish Kokoro playback. Select Speak to retry."}); sendErr != nil {
			log.Printf("Kokoro stream error delivery failed: %T", sendErr)
		}
	}
	return true
}
