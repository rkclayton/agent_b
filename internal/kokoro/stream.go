package kokoro

import (
	"context"
	"sync"
	"time"
)

type Chunk struct{ Text, End string }

// Stream overlaps inference on the same read-only model. Only a fixed window
// of results can be outstanding, including when the sink or first piece stalls.
// Drain all calls before returning so that the caller can safely close the model.
func (r *Reader) Stream(ctx context.Context, chunks []Chunk, voice string, limit, workers int, send func([]byte) error) error {
	var pieces []Piece
	ends := make([]int, len(chunks))
	for i, c := range chunks {
		pieces = append(pieces, r.Pieces(c.Text, c.End)...)
		ends[i] = len(pieces)
	}
	return streamPieces(ctx, pieces, ends, limit, workers, func(ctx context.Context, p Piece) ([]float32, error) { return r.Render(ctx, p, voice) }, send)
}

func streamPieces(ctx context.Context, pieces []Piece, ends []int, limit, workers int, render func(context.Context, Piece) ([]float32, error), send func([]byte) error) error {
	type result struct {
		audio []float32
		err   error
	}
	workers = max(1, min(workers, len(pieces)))
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	jobs := make(chan int, workers*2)
	defer func() { cancel(); close(jobs); wg.Wait() }()
	slots := make([]chan result, cap(jobs))
	for i := range slots {
		slots[i] = make(chan result, 1)
	}
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				if ctx.Err() != nil {
					return
				}
				call, stop := context.WithTimeout(ctx, 2*time.Minute)
				audio, err := render(call, pieces[i])
				stop()
				slots[i%len(slots)] <- result{audio, err}
			}
		}()
	}
	for i := 0; i < min(len(slots), len(pieces)); i++ {
		jobs <- i
	}
	index := 0
	for _, end := range ends {
		wav, err := encodePieces(pieces[index:end], limit, func(Piece) ([]float32, error) {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case got := <-slots[index%len(slots)]:
				if next := index + len(slots); next < len(pieces) {
					jobs <- next
				}
				index++
				return got.audio, got.err
			}
		})
		if err != nil {
			return err
		}
		if err = send(wav); err != nil {
			return err
		}
	}
	return nil
}
