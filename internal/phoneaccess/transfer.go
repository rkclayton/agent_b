package phoneaccess

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// lifetime is how long an idle transfer is kept, as long as a request unit lives.
const lifetime = 5 * time.Minute

// DecodeFields decodes a phone's body into value, refusing a field value does not have.
func DecodeFields(body json.RawMessage, value any) bool {
	if strings.TrimSpace(string(body)) == "null" {
		return false
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	return decoder.Decode(value) == nil
}

// TransferLimit is the largest file a phone sends or fetches.
const TransferLimit = 500_000_000

// FileName is whether name is a plain file name.
func FileName(name string) bool {
	return filepath.IsLocal(name) && name != "." && !strings.ContainsAny(name, "/\\:\x00\r\n")
}

const ChunkSize = 512 << 10

// TransferKey is what one transfer is of; a chunk for another key is refused.
type TransferKey struct {
	Device, Chat, Name, Run, Digest, Transfer, Exchange string
	OutputID, MIME                                      string
	Flow, Photo                                         string
	Index                                               int
	Size                                                int64
}

// Each direction holds one private spool. Expiry and Close release interrupted transfers.
type Transfer struct {
	Mu      sync.Mutex
	Key     TransferKey
	File    *os.File
	Offset  int64
	timer   *time.Timer
	expires time.Time
}

func (t *Transfer) Begin(key TransferKey) error {
	t.Clear()
	file, err := TempFile()
	if err != nil {
		return err
	}
	t.Key, t.File = key, file
	t.Touch()
	return nil
}

func (t *Transfer) Touch() {
	t.expires = time.Now().Add(lifetime)
	if t.timer != nil {
		t.timer.Reset(lifetime)
		return
	}
	t.timer = time.AfterFunc(lifetime, func() {
		t.Mu.Lock()
		defer t.Mu.Unlock()
		if !time.Now().Before(t.expires) {
			t.Clear()
		}
	})
}

func (t *Transfer) Clear() {
	if t.timer != nil {
		t.timer.Stop()
		t.timer = nil
	}
	if t.File != nil {
		t.File.Close()
		t.File = nil
	}
	t.Offset = 0
}

// UploadsPerPairing is how many uploads one pairing may have open at once; each idles
// out after lifetime (item 3bx; it was one for every phone together).
const UploadsPerPairing = 4

type UploadSpool struct {
	Mu   sync.Mutex
	Open map[string]*Transfer // by transfer id
}

// live counts device's open uploads and forgets those that idled out. Called with mu held.
func (s *UploadSpool) Live(device string) int {
	count := 0
	for id, t := range s.Open {
		t.Mu.Lock()
		gone, mine := t.File == nil, t.Key.Device == device
		t.Mu.Unlock()
		if gone {
			delete(s.Open, id)
		} else if mine {
			count++
		}
	}
	return count
}

func (s *UploadSpool) Add(id string, t *Transfer) {
	if s.Open == nil {
		s.Open = map[string]*Transfer{}
	}
	s.Open[id] = t
}

func (s *UploadSpool) Close() {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	for id, t := range s.Open {
		t.Close()
		delete(s.Open, id)
	}
}

func (t *Transfer) Close() {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	t.Clear()
}

// Chunk is the part of a staged download that starts at offset.
func (t *Transfer) Chunk(offset int64) (int, any) {
	if offset < 0 || offset > t.Key.Size {
		return problem(400, "invalid file offset")
	}
	t.Touch()
	chunk := make([]byte, min(int64(ChunkSize), t.Key.Size-offset))
	if _, err := t.File.ReadAt(chunk, offset); err != nil {
		t.Clear()
		return problem(500, "could not read staged file")
	}
	next := offset + int64(len(chunk))
	if next == t.Key.Size {
		defer t.Clear()
	}
	body := map[string]any{"name": t.Key.Name, "bytes": t.Key.Size, "sha256": t.Key.Digest, "offset": offset, "next": next, "content": base64.RawURLEncoding.EncodeToString(chunk)}
	if t.Key.MIME != "" {
		body["mime"] = t.Key.MIME
	}
	return 200, body
}
