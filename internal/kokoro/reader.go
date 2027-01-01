package kokoro

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

type Reader struct {
	*Engine
	Dictionary
	voices map[string][]byte
	vocab  map[string]int64
}

func ReadVoice(path string) ([]byte, error) {
	z, err := zip.OpenReader(path)
	if err != nil {
		return nil, err
	}
	defer z.Close()
	for _, f := range z.File {
		if strings.HasSuffix(f.Name, "/data/0") && f.UncompressedSize64 == 510*1024 {
			stream, err := f.Open()
			if err != nil {
				return nil, err
			}
			defer stream.Close()
			data, err := io.ReadAll(io.LimitReader(stream, 510*1024+1))
			if err != nil {
				return nil, err
			}
			if len(data) == 510*1024 {
				return data, nil
			}
		}
	}
	return nil, errors.New("invalid voice rows")
}

func New(root, dir, voices string) (*Reader, error) {
	d, err := readDictionary(root)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(filepath.Join(root, "vocab_index.json"))
	if err != nil {
		return nil, err
	}
	var index struct{ Vocab map[string]int64 }
	if err = json.Unmarshal(raw, &index); err != nil {
		return nil, err
	}
	r := &Reader{Dictionary: d, vocab: index.Vocab, voices: map[string][]byte{}}
	for _, v := range []string{"af_bella", "af_heart", "am_adam"} {
		r.voices[v], err = ReadVoice(filepath.Join(voices, v+".pt"))
		if err != nil {
			return nil, err
		}
	}
	r.Engine, err = Open(root, dir)
	if err != nil {
		return nil, err
	}
	return r, nil
}

func (r *Reader) IDs(s string) []int64 {
	ids := make([]int64, 0, len(s))
	for _, c := range s {
		if n := r.vocab[string(c)]; n > 0 && n < 178 {
			ids = append(ids, n)
		}
	}
	return ids
}

func (r *Reader) Render(ctx context.Context, p Piece, voice string) ([]float32, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	raw, err := r.Infer(r.IDs(p.Phones), r.voices[voice], p.Speed)
	if errors.Is(err, ErrCapacity) {
		words := strings.Fields(p.Phones)
		if len(words) > 1 {
			a, b := p, p
			a.Phones = strings.Join(words[:len(words)/2], " ")
			a.Pause = breath
			b.Phones = strings.Join(words[len(words)/2:], " ")
			left, err := r.Render(ctx, a, voice)
			if err != nil {
				return nil, err
			}
			right, err := r.Render(ctx, b, voice)
			return append(left, right...), err
		}
	}
	if err != nil {
		return nil, err
	}
	for _, v := range raw {
		if math.IsNaN(float64(v)) || v > 2 || v < -2 {
			return nil, errors.New("invalid speech amplitude")
		}
	}
	return Shape(raw, p.Pause), nil
}

func (r *Reader) WAV(ctx context.Context, text, end, voice string, limit int) ([]byte, error) {
	return encodePieces(r.Pieces(text, end), limit, func(p Piece) ([]float32, error) { return r.Render(ctx, p, voice) })
}

func encodePieces(pieces []Piece, limit int, render func(Piece) ([]float32, error)) ([]byte, error) {
	pcm := make([]byte, 44)
	for _, p := range pieces {
		data, err := render(p)
		if err != nil {
			return nil, err
		}
		if len(pcm)+2*len(data) > limit {
			return nil, errors.New("speech response too large")
		}
		pcm = slices.Grow(pcm, len(data)*2)
		for _, x := range data {
			pcm = binary.LittleEndian.AppendUint16(pcm, uint16(int16(max(-1, min(1, x))*32767)))
		}
	}
	if len(pcm) == 44 {
		return nil, errors.New("empty speech")
	}
	header := bytes.NewBuffer(pcm[:0])
	header.WriteString("RIFF")
	binary.Write(header, binary.LittleEndian, uint32(len(pcm)-8))
	header.WriteString("WAVEfmt ")
	binary.Write(header, binary.LittleEndian, []uint32{16, 65537, sampleRate, sampleRate * 2, 16<<16 | 2})
	header.WriteString("data")
	binary.Write(header, binary.LittleEndian, uint32(len(pcm)-44))
	return pcm, nil
}
