package capture

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

var ErrConflict = errors.New("capture id already holds different content")
var ErrInvalid = errors.New("invalid capture transfer")

// Store validates the entire transfer before publishing a folder. Images are
// copied once, without buffering their contents. The transport bounds size.
func Store(root, id string, src io.Reader, size int64, inbox bool) (Record, bool, error) {
	var record Record
	if !ValidID(id) || size < 4 {
		return record, false, ErrInvalid
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return record, false, err
	}
	tmp, err := os.MkdirTemp(root, ".incoming-")
	if err != nil {
		return record, false, err
	}
	defer os.RemoveAll(tmp)
	digest := sha256.New()
	reader := io.TeeReader(io.LimitReader(src, size), digest)
	var n uint32
	if binary.Read(reader, binary.BigEndian, &n) != nil || n > MaxRecordBytes || int64(n) > size-4 {
		return record, false, ErrInvalid
	}
	raw := make([]byte, n)
	if _, err = io.ReadFull(reader, raw); err != nil {
		return record, false, ErrInvalid
	}
	record, err = Decode(raw)
	if err != nil || record.ID != id {
		return Record{}, false, ErrInvalid
	}
	remaining := size - 4 - int64(n)
	if err = os.Mkdir(filepath.Join(tmp, "images"), 0700); err != nil {
		return record, false, err
	}
	for _, image := range record.Images {
		if image.Bytes > remaining {
			return record, false, ErrInvalid
		}
		remaining -= image.Bytes
		f, err := os.OpenFile(filepath.Join(tmp, "images", image.Name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return record, false, err
		}
		hash := sha256.New()
		_, err = io.CopyN(io.MultiWriter(f, hash), reader, image.Bytes)
		err = errors.Join(err, f.Close())
		if err != nil {
			return record, false, err
		}
		if fmt.Sprintf("%x", hash.Sum(nil)) != image.SHA256 {
			return record, false, ErrInvalid
		}
	}
	if remaining != 0 {
		return record, false, ErrInvalid
	}
	sum := fmt.Sprintf("%x", digest.Sum(nil))
	dest := filepath.Join(root, id)
	if old, err := os.ReadFile(filepath.Join(dest, "digest")); err == nil {
		if string(old) != sum {
			return record, false, ErrConflict
		}
		return record, true, nil
	} else if !os.IsNotExist(err) {
		return record, false, err
	}
	files := map[string][]byte{"capture.json": raw, "text.txt": []byte(record.Text), "digest": []byte(sum)}
	if inbox {
		files["inbox"] = nil
	}
	for name, b := range files {
		if err = os.WriteFile(filepath.Join(tmp, name), b, 0600); err != nil {
			return record, false, err
		}
	}
	if err = os.Rename(tmp, dest); err != nil {
		return record, false, err
	}
	return record, false, nil
}
