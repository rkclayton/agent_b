package kokoro

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestSilenceKeepsQuietFinals(t *testing.T) {
	const frame = sampleRate / 200
	x := make([]float32, 200*frame)
	x[40*frame+1] = .2
	x[130*frame+1] = .002
	for _, pause := range []int{breath, comma, sentence, row, paragraph} {
		y := Shape(x, pause)
		a, b := slices.Index(y, float32(.2)), slices.Index(y, float32(.002))
		if a < 0 || b-a != frame+sampleRate*breath/1000 || len(y)-b != 2*frame-1+sampleRate*pause/1000 {
			t.Fatalf("gap %d, first %d quiet %d total %d", pause, a, b, len(y))
		}
	}
}
func TestPieceBoundaries(t *testing.T) {
	d := Dictionary{"one": "wʌn", "two": "tu", "three": "θɹi", "four": "fɔɹ"}
	pieces := d.Pieces("One two three. One, two three four. One.", "row")
	if len(pieces) != 4 {
		t.Fatal(pieces)
	}
	for i, expected := range []int{500, 150, 500, 350} {
		if pieces[i].Pause != expected || pieces[i].Speed != []float32{.9, 1, 1, .9}[i] {
			t.Fatal(pieces)
		}
	}
	if p := d.Pieces("One.", "paragraph"); p[0].Pause != 700 {
		t.Fatal(p)
	}
	for _, p := range d.Pieces("A CSV or JSON file.", "") {
		if p.Phones != "" && bytes.Contains([]byte(p.Phones), []byte("ʤˈA")) && !bytes.Contains([]byte(p.Phones), []byte(d.Sounds("JSON"))) {
			t.Fatal(p)
		}
	}
}
func TestVoiceStorageOnly(t *testing.T) {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for _, name := range []string{"voice/data.pkl", "voice/data/0"} {
		f, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.Write(bytes.Repeat([]byte{byte(len(name))}, 510*1024)); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "voice.pt")
	if err := os.WriteFile(path, b.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	raw, err := ReadVoice(path)
	if err != nil || len(raw) != 510*1024 || raw[0] != byte(len("voice/data/0")) {
		t.Fatalf("%d bytes, %v", len(raw), err)
	}
}
