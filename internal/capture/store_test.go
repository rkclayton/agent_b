package capture

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestCaptureVectorsAndReplay(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "docs", "capture-v1-vectors.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Example string
		Capture json.RawMessage
		Files   map[string]string
	}
	if err = json.Unmarshal(raw, &cases); err != nil || len(cases) != 4 {
		t.Fatal("capture vectors", err)
	}
	for _, tc := range cases {
		t.Run(tc.Example, func(t *testing.T) {
			r, err := Decode(tc.Capture)
			if err != nil {
				t.Fatal(err)
			}
			r.Pages = append(r.Pages, r.Pages[0])
			modified, _ := json.Marshal(r)
			pack := func(raw []byte) []byte {
				var b bytes.Buffer
				binary.Write(&b, binary.BigEndian, uint32(len(raw)))
				b.Write(raw)
				for _, i := range r.Images {
					data, err := base64.StdEncoding.DecodeString(tc.Files[i.Name])
					if err != nil {
						t.Fatal(err)
					}
					b.Write(data)
				}
				return b.Bytes()
			}
			root := t.TempDir()
			wire := pack(tc.Capture)
			for i := range 2 {
				_, dup, err := Store(root, r.ID, bytes.NewReader(wire), int64(len(wire)), Destination{})
				if err != nil || dup != (i == 1) {
					t.Fatalf("store %d: %v %v", i, dup, err)
				}
			}
			changed := pack(modified)
			if _, _, err := Store(root, r.ID, bytes.NewReader(changed), int64(len(changed)), Destination{}); !errors.Is(err, ErrConflict) {
				t.Fatal(err)
			}
			b, err := os.ReadFile(filepath.Join(root, r.ID, "capture.json"))
			if err != nil || !bytes.Equal(b, tc.Capture) {
				t.Fatal("original record changed")
			}
		})
	}
}
