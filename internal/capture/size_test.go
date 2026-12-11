package capture

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"testing"
	"time"
)

type zeros struct{}

func (zeros) Read(b []byte) (int, error) { clear(b); return len(b), nil }

// Measure the full 500 MB transfer ceiling with generated input.
func BenchmarkStoreFullTransfer354(b *testing.B) {
	const total int64 = 500000000
	record := Record{V: 1, CapturedAt: time.Unix(1, 0).UTC(), Source: Source{Device: "phone", Engine: "scan"}, Pages: []Page{{Image: "image.png"}}, Images: []Image{{Name: "image.png", MediaType: "image/png", SHA256: fmt.Sprintf("%064x", 0), Bytes: total}}}
	root := b.TempDir()
	record.ID = NewID()
	raw, _ := json.Marshal(record)
	size := total - int64(len(raw)) - 4
	record.Images[0].Bytes = size
	h := sha256.New()
	io.CopyN(h, zeros{}, size)
	record.Images[0].SHA256 = fmt.Sprintf("%x", h.Sum(nil))
	b.ResetTimer()
	b.ReportAllocs()
	b.SetBytes(total)
	for i := 0; i < b.N; i++ {
		record.ID = NewID()
		raw, _ = json.Marshal(record)
		var header bytes.Buffer
		binary.Write(&header, binary.BigEndian, uint32(len(raw)))
		header.Write(raw)
		if int64(header.Len())+size != total {
			b.Fatal("invalid fixture size")
		}
		if _, _, err := Store(root, record.ID, io.MultiReader(&header, io.LimitReader(zeros{}, size)), total, Destination{}); err != nil {
			b.Fatal(err)
		}
	}
}
