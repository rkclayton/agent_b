package web

import (
	"bytes"
	"image"
	"image/png"
	"io"
	"math"
	"net/http"

	"golang.org/x/image/draw"
	"harness/internal/delivery"
)

func (s *Server) finishedThumbnail(w http.ResponseWriter, r *http.Request, exchange string) {
	missing := func() { http.NotFound(w, r) }
	item, err := s.listedFile("", exchange, r.URL.Query().Get("thumb"))
	if err != nil || item.Size > generatedDecodeBytes {
		missing()
		return
	}
	f, _, err := delivery.OpenFinished(exchange, item)
	if err != nil {
		missing()
		return
	}
	defer f.Close()
	state := &s.finished
	state.thumbMu.Lock()
	defer state.thumbMu.Unlock()
	data := state.thumbs[item]
	if data == nil {
		config, _, err := image.DecodeConfig(io.LimitReader(f, item.Size))
		if err != nil || config.Height < 1 || config.Width < 1 || config.Width > generatedDecodePixels/config.Height {
			missing()
			return
		}
		if _, err = f.Seek(0, 0); err != nil {
			missing()
			return
		}
		src, _, err := image.Decode(io.LimitReader(f, item.Size))
		if err != nil {
			missing()
			return
		}
		ratio := min(1., 44./float64(config.Width), 32./float64(config.Height))
		dst := image.NewRGBA(image.Rect(0, 0, max(1, int(math.Round(ratio*float64(config.Width)))), max(1, int(math.Round(ratio*float64(config.Height))))))
		draw.ApproxBiLinear.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Src, nil)
		var buf bytes.Buffer
		if png.Encode(&buf, dst) != nil {
			missing()
			return
		}
		data = buf.Bytes()
		if state.thumbs == nil {
			state.thumbs = make(map[delivery.Finished][]byte)
		}
		if len(state.thumbs) >= 64 {
			for k := range state.thumbs {
				delete(state.thumbs, k)
				break
			}
		}
		state.thumbs[item] = data
	}
	w.Header().Set("Content-Type", "image/png")
	w.Write(data)
}
