package delivery

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func incrementCount(r *os.Root, id string) error {
	var h home
	if err := readRecord(r, homeKey(id), &h); err != nil {
		return err
	}
	h.Count++
	return writeRecord(r, homeKey(id), h)
}
func pageKey(id, name string) string { return filepath.Join(stateDir, key(id), "p-"+key(name)) }

// FinishedCounts reads only delivery records at startup. On focus it
// reconciles directories that changed in Explorer.
func FinishedCounts(exchange string, ids map[string]string, focus bool) (map[string]int, error) {
	treeMu.Lock()
	defer treeMu.Unlock()
	out := map[string]int{}
	r, err := tree(exchange, false)
	if os.IsNotExist(err) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	defer r.Close()
	for id, folder := range ids {
		var h home
		err = readRecord(r, homeKey(id), &h)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if focus && owns(r, h) {
			if st, e := r.Lstat(h.Dir); e == nil && st.ModTime().UnixNano() != h.Checked {
				files, e := readFinished(r, id, h, false)
				if e != nil {
					return nil, e
				}
				h.Count, h.Checked = len(files), st.ModTime().UnixNano()
				if e = writeRecord(r, homeKey(id), h); e != nil {
					return nil, e
				}
			}
		}
		out[folder] += h.Count
	}
	return out, nil
}

type Finished struct {
	Key, Name string
	Size      int64
	Modified  time.Time
	Page      bool
}

// FinishedDirectory resolves only the directory registered to this chat.
func FinishedDirectory(exchange, id string) (string, time.Time, error) {
	treeMu.Lock()
	defer treeMu.Unlock()
	r, err := tree(exchange, false)
	if err != nil {
		return "", time.Time{}, err
	}
	defer r.Close()
	h, err := lookup(r, id)
	if err != nil {
		return "", time.Time{}, err
	}
	info, err := r.Lstat(h.Dir)
	if err != nil {
		return "", time.Time{}, err
	}
	return filepath.Join(r.Name(), filepath.Dir(h.Dir)), info.ModTime(), nil
}

func pageMatches(r *os.Root, id, dir, name string) bool {
	if !strings.EqualFold(filepath.Ext(name), ".html") {
		return false
	}
	var p receipt
	if readRecord(r, pageKey(id, name), &p) != nil || p.Name != name {
		return false
	}
	got, err := rootHash(r, filepath.Join(dir, name))
	return err == nil && got == p.Digest
}

func ListFinished(exchange, id string) ([]Finished, error) {
	treeMu.Lock()
	defer treeMu.Unlock()
	r, err := tree(exchange, false)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	h, err := lookup(r, id)
	if err != nil {
		return nil, err
	}
	return readFinished(r, id, h, true)
}

func readFinished(r *os.Root, id string, h home, pages bool) ([]Finished, error) {
	dir, err := r.Open(h.Dir)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	entries, err := dir.Readdir(-1)
	if err != nil {
		return nil, err
	}
	out := make([]Finished, 0, len(entries))
	for _, e := range entries {
		name := e.Name()
		if !e.Mode().IsRegular() || strings.EqualFold(name, ownerFile) || !bare(name) {
			continue
		}
		out = append(out, Finished{id, name, e.Size(), e.ModTime().UTC(), pages && pageMatches(r, id, h.Dir, name)})
	}
	return out, nil
}

// OpenFinished rechecks both ownership and the listed version, even for
// desktop actions. A page must still match its own delivery receipt.
func OpenFinished(exchange string, item Finished) (*os.File, bool, error) {
	treeMu.Lock()
	defer treeMu.Unlock()
	if !bare(item.Name) || strings.EqualFold(item.Name, ownerFile) {
		return nil, false, os.ErrInvalid
	}
	r, err := tree(exchange, false)
	if err != nil {
		return nil, false, err
	}
	defer r.Close()
	h, err := lookup(r, item.Key)
	if err != nil {
		return nil, false, err
	}
	dir, err := r.OpenRoot(h.Dir)
	if err != nil {
		return nil, false, err
	}
	defer dir.Close()
	st, err := dir.Lstat(item.Name)
	if err != nil || !st.Mode().IsRegular() || st.Size() != item.Size || !st.ModTime().Equal(item.Modified) {
		return nil, false, os.ErrNotExist
	}
	f, err := dir.Open(item.Name)
	if err != nil {
		return nil, false, err
	}
	actual, err := f.Stat()
	if err != nil || !os.SameFile(actual, st) {
		f.Close()
		return nil, false, errors.New("finished file changed")
	}
	page := item.Page && pageMatches(r, item.Key, h.Dir, item.Name)
	if page {
		const prefix = `<!doctype html><html><head><meta charset="utf-8"><meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; font-src data:; img-src data:; base-uri 'none'; form-action 'none'">`
		b := make([]byte, len(prefix))
		_, err = io.ReadFull(f, b)
		page = err == nil && string(b) == prefix
		if _, err = f.Seek(0, 0); err != nil {
			f.Close()
			return nil, false, err
		}
	}
	return f, page, nil
}
