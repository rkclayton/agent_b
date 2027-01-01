package kokoro

import (
	"context"
	"encoding/binary"
	"errors"
	"sync/atomic"
	"testing"
)

func TestStreamingPiecesStayInOrder836(t *testing.T) {
	pieces := make([]Piece, 320)
	var ends []int
	for i := range pieces {
		pieces[i].Pause = i
		if i%10 == 9 {
			ends = append(ends, i+1)
		}
	}
	first := make(chan struct{})
	var active, peak atomic.Int32
	render := func(ctx context.Context, p Piece) ([]float32, error) {
		n := active.Add(1)
		defer active.Add(-1)
		for old := peak.Load(); old < n && !peak.CompareAndSwap(old, n); old = peak.Load() {
		}
		switch p.Pause {
		case 0:
			<-first
		case 1:
			close(first)
		}
		return []float32{float32(p.Pause) / 32767}, nil
	}
	count := 0
	err := streamPieces(t.Context(), pieces, ends, 4096, 10, render, func(wav []byte) error {
		if len(wav) != 64 {
			t.Fatalf("length %d", len(wav))
		}
		for i := 44; i < len(wav); i += 2 {
			if int(binary.LittleEndian.Uint16(wav[i:])) != count {
				t.Fatalf("out of order at %d", count)
			}
			count++
		}
		return nil
	})
	if err != nil || count != len(pieces) || active.Load() != 0 || peak.Load() > 10 {
		t.Fatal(err, count, active.Load(), peak.Load())
	}
	first = make(chan struct{})
	stopped := errors.New("stop")
	err = streamPieces(t.Context(), pieces, ends, 4096, 10, render, func([]byte) error { return stopped })
	if !errors.Is(err, stopped) || active.Load() != 0 {
		t.Fatal(err, active.Load())
	}
}
