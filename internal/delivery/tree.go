package delivery

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode"

	"harness/internal/chatstore"
)

// A directory is owned only when its random marker matches the chat's
// receipt. Never infer ownership from a display name.
var treeMu sync.Mutex

const stateDir = ".agentb"
const ownerFile = ".agentb-owner"

type home struct {
	Checked                        int64
	Count                          int
	Dir, Next, Owner, Group, Label string
}
type receipt struct{ Name, Digest string }

func key(s string) string      { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }
func homeKey(id string) string { return filepath.Join(stateDir, key(id)+".json") }
func sourceKey(id, path string) string {
	return filepath.Join(stateDir, key(id), "s-"+key(strings.ToLower(filepath.ToSlash(filepath.Clean(path)))))
}
func aliasKey(id, name string) string {
	return filepath.Join(stateDir, key(id), "a-"+key(strings.ToLower(name)))
}
func component(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || strings.ContainsRune("()[]{}", r) {
			return -1
		}
		return r
	}, s)
	var b strings.Builder
	for _, r := range s {
		if b.Len() >= 58 {
			break
		}
		b.WriteRune(r)
	}
	v := chatstore.SanitizeName(b.String())
	if !filepath.IsLocal(v) || strings.EqualFold(v, stateDir) || strings.EqualFold(v, "Older") {
		v = "_" + v
	}
	return v
}
func bare(name string) bool {
	return filepath.IsLocal(name) && filepath.Base(name) == name && !strings.ContainsAny(name, `/\:`) && name != "." && strings.TrimRight(name, ". ") == name
}
func checkedDir(root *os.Root, dir string, create bool) error {
	path := ""
	for _, part := range strings.Split(dir, string(os.PathSeparator)) {
		if !bare(part) {
			return fmt.Errorf("invalid finished folder component")
		}
		path = filepath.Join(path, part)
		st, err := root.Lstat(path)
		if os.IsNotExist(err) && create {
			if e := root.Mkdir(path, 0755); e != nil && !os.IsExist(e) {
				return e
			}
			st, err = root.Lstat(path)
		}
		if err != nil {
			return err
		}
		if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("finished folder is a link or not a directory")
		}
	}
	return nil
}
func tree(exchange string, create bool) (*os.Root, error) {
	r, err := os.OpenRoot(exchange)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	if err = checkedDir(r, "Files", create); err != nil {
		return nil, err
	}
	root, err := r.OpenRoot("Files")
	if err != nil {
		return nil, err
	}
	if err = checkedDir(root, stateDir, create); err != nil {
		root.Close()
		return nil, err
	}
	return root, nil
}
func readRecord(r *os.Root, path string, v any) error {
	info, err := r.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > 16384 {
		return errors.New("invalid delivery record")
	}
	b, err := r.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}
func writeRecord(r *os.Root, path string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	tmp := filepath.Join(stateDir, rand.Text())
	if err := r.WriteFile(tmp, data, 0600); err != nil {
		return err
	}
	defer r.Remove(tmp)
	return r.Rename(tmp, path)
}
func owns(r *os.Root, h home) bool {
	if len(strings.Split(h.Dir, string(os.PathSeparator))) != 2 || h.Owner == "" || checkedDir(r, h.Dir, false) != nil {
		return false
	}
	var token string
	return readRecord(r, filepath.Join(h.Dir, ownerFile), &token) == nil && token == h.Owner
}
func lookup(r *os.Root, id string) (home, error) {
	var h home
	if err := readRecord(r, homeKey(id), &h); err != nil {
		return h, err
	}
	if !owns(r, h) {
		h.Dir = h.Next
		if !owns(r, h) {
			return h, errors.New("finished directory ownership changed")
		}
	}
	return h, nil
}

func place(r *os.Root, id, group, label string) (home, error) {
	group, label = component(group), component(label)
	h, err := lookup(r, id)
	fresh := os.IsNotExist(err)
	if !fresh {
		if err != nil {
			return h, err
		}
		if group == h.Group && label == h.Label {
			if h.Next != "" {
				h.Next = ""
				return h, writeRecord(r, homeKey(id), h)
			}
			return h, nil
		}
	}
	if err := checkedDir(r, group, true); err != nil {
		return h, err
	}
	if err := checkedDir(r, filepath.Join(stateDir, key(id)), true); err != nil {
		return h, err
	}
	for n := 1; ; n++ {
		name := label
		if n > 1 {
			name = fmt.Sprintf("%s-%d", label, n)
		}
		dir := filepath.Join(group, name)
		if fresh {
			err = r.Mkdir(dir, 0755)
			if os.IsExist(err) {
				continue
			}
			if err != nil {
				return h, err
			}
			h.Owner = rand.Text()
			if err = writeRecord(r, filepath.Join(dir, ownerFile), h.Owner); err != nil {
				return h, err
			}
		} else if !strings.EqualFold(dir, h.Dir) {
			if _, err = r.Lstat(dir); err == nil {
				continue
			} else if !os.IsNotExist(err) {
				return h, err
			}
			h.Next = dir
			if err = writeRecord(r, homeKey(id), h); err != nil {
				return h, err
			}
			if err = r.Rename(h.Dir, dir); err != nil {
				return h, err
			}
		} else {
			dir = h.Dir
		}
		h.Dir, h.Next, h.Group, h.Label = dir, "", group, label
		return h, writeRecord(r, homeKey(id), h)
	}
}

func rootHash(r *os.Root, path string) (string, error) {
	st, err := r.Lstat(path)
	if err != nil {
		return "", err
	}
	if !st.Mode().IsRegular() {
		return "", fmt.Errorf("destination is not a regular file")
	}
	f, err := r.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}
func copyInto(r *os.Root, dir, id, source, base string, input io.Reader, size int64, digest string) (name, status string, err error) {
	path := sourceKey(id, source)
	var old receipt
	if err = readRecord(r, path, &old); err != nil && !os.IsNotExist(err) {
		return "", "", err
	}
	replace := false
	if bare(old.Name) {
		actual, e := rootHash(r, filepath.Join(dir, old.Name))
		if e == nil && actual == old.Digest {
			if actual == digest {
				return old.Name, "identical", nil
			}
			name = old.Name
			replace = true
		} else if e != nil && !os.IsNotExist(e) {
			return "", "", e
		}
	}
	tmp := filepath.Join(stateDir, rand.Text())
	f, err := r.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if err != nil {
		return "", "", err
	}
	defer r.Remove(tmp)
	hash := sha256.New()
	count, err := io.Copy(io.MultiWriter(f, hash), io.LimitReader(input, size+1))
	if err == nil && (count != size || fmt.Sprintf("%x", hash.Sum(nil)) != digest) {
		err = errors.New("source changed during copy")
	}
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return "", "", err
	}
	if replace {
		target := filepath.Join(dir, name)
		if actual, e := rootHash(r, target); e == nil && actual == old.Digest {
			err = r.Rename(tmp, target)
		} else {
			replace = false
		}
	}
	if !replace {
		for n := 1; ; n++ {
			name = collisionName(base, n)
			if !bare(name) {
				return "", "", errors.New("invalid finished file name")
			}
			err = r.Link(tmp, filepath.Join(dir, name))
			if !os.IsExist(err) {
				break
			}
		}
	}
	if err != nil {
		return "", "", err
	}
	if err = writeRecord(r, path, receipt{name, digest}); err != nil {
		return "", "", err
	}
	if !replace {
		if err = incrementCount(r, id); err != nil {
			return "", "", err
		}
	}
	return name, "copied", nil
}

// ResolveName accepts only the bare name on the original receipt. Migration
// aliases stay relative to the chat so they follow later moves.
func ResolveName(exchange, id, name string, digest ...string) (string, error) {
	if !bare(name) {
		return "", os.ErrInvalid
	}
	treeMu.Lock()
	defer treeMu.Unlock()
	r, err := tree(exchange, false)
	if os.IsNotExist(err) {
		return name, nil
	}
	if err != nil {
		return "", err
	}
	defer r.Close()
	h, err := lookup(r, id)
	if os.IsNotExist(err) {
		return name, nil
	}
	if err != nil {
		return "", err
	}
	var a receipt
	if err = readRecord(r, aliasKey(id, name), &a); err == nil {
		if !bare(a.Name) && !(filepath.Dir(a.Name) == "older" && bare(filepath.Base(a.Name))) {
			return "", os.ErrInvalid
		}
		if len(digest) == 0 || digest[0] == a.Digest {
			name = a.Name
		}
	} else if !os.IsNotExist(err) {
		return "", err
	}
	dir := filepath.Join(h.Dir, filepath.Dir(name))
	if err = checkedDir(r, dir, false); err != nil {
		return "", err
	}
	rel := filepath.Join(h.Dir, name)
	st, err := r.Lstat(rel)
	if os.IsNotExist(err) && a.Name == "" {
		return name, nil
	}
	if err != nil {
		return "", err
	}
	if !st.Mode().IsRegular() || strings.EqualFold(name, ownerFile) {
		return "", os.ErrInvalid
	}
	return filepath.Join("Files", rel), nil
}
