package capturing

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"harness/internal/capture"
	"harness/internal/events"
	"harness/internal/tools"
)

// A completed direct delivery or an explicit removal leaves only its digest.
// This lets a late retry receive its original success without restoring data.
func Receipt(root, id string) (string, error) {
	b, err := os.ReadFile(filepath.Join(root, "receipts", id))
	if os.IsNotExist(err) {
		return "", nil
	}
	return string(b), err
}

// Finish removes a delivered capture and keeps only its digest.
func Finish(root, id string) error {
	folder := filepath.Join(root, id)
	digest, err := os.ReadFile(filepath.Join(folder, "digest"))
	if err != nil {
		return err
	}
	dir := filepath.Join(root, "receipts")
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	path := filepath.Join(dir, id)
	if err = os.Link(filepath.Join(folder, "digest"), path); err != nil {
		old, readErr := os.ReadFile(path)
		if readErr != nil || !bytes.Equal(old, digest) {
			return err
		}
	}
	return os.RemoveAll(folder)
}

// List is up to 50 inbox capture ids after after, in order, and whether there are more.
func List(root, after string) ([]string, bool, error) {
	const limit = 50
	result := make([]string, 0, limit+1)
	d, err := os.Open(root)
	if os.IsNotExist(err) {
		return result, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	defer d.Close()
	for {
		entries, err := d.ReadDir(64)
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, false, err
		}
		for _, entry := range entries {
			id := entry.Name()
			if !entry.IsDir() || !capture.ValidID(id) || id <= after {
				continue
			}
			pos := sort.SearchStrings(result, id)
			if pos > limit {
				continue
			}
			if _, err := os.Stat(filepath.Join(root, id, "inbox")); os.IsNotExist(err) {
				continue
			} else if err != nil {
				return nil, false, err
			}
			result = append(result, "")
			copy(result[pos+1:], result[pos:])
			result[pos] = id
			if len(result) > limit+1 {
				result = result[:limit+1]
			}
		}
	}
	return result[:min(len(result), limit)], len(result) > limit, nil
}

// ChatCopies links a capture's files into a chat's attachments, as owner.
func ChatCopies(workspace, folder string, r capture.Record, owner string) ([]events.Attachment, error) {
	prefix := "capture-" + r.ID + "-" + owner
	dir, err := tools.Resolve(workspace, "attachments")
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	anchorDir, err := tools.Resolve(workspace, filepath.ToSlash(filepath.Join("attachments", ".agentb-index", "capture-"+owner)))
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(anchorDir, 0700); err != nil {
		return nil, err
	}
	out := make([]events.Attachment, 0, 2+len(r.Images))
	add := func(name string, reader io.Reader) error {
		tmp, err := os.CreateTemp(dir, ".capture-*")
		if err != nil {
			return err
		}
		defer os.Remove(tmp.Name())
		hash := sha256.New()
		n, err := io.Copy(io.MultiWriter(tmp, hash), reader)
		err = errors.Join(err, tmp.Close())
		if err != nil {
			return err
		}
		digest := fmt.Sprintf("%x", hash.Sum(nil))
		dest := filepath.Join(dir, name)
		anchor := filepath.Join(anchorDir, digest+"-"+name)
		if err = os.Link(tmp.Name(), anchor); err != nil {
			if !os.IsExist(err) {
				return err
			}
			info, e := os.Lstat(anchor)
			if e != nil || !info.Mode().IsRegular() {
				return errors.New("invalid capture copy")
			}
			existing, e := fileSHA256(anchor)
			if e != nil || existing != digest {
				return errors.New("capture copy changed")
			}
		}
		if err = os.Link(anchor, dest); err != nil {
			original, e1 := os.Lstat(anchor)
			existing, e2 := os.Lstat(dest)
			if e1 != nil || e2 != nil || !os.SameFile(original, existing) {
				return errors.New("capture attachment name in use")
			}
		}
		out = append(out, events.Attachment{Path: "attachments/" + name, Bytes: n, SHA256: digest})
		return nil
	}
	addFile := func(name, path string) error {
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		return add(name, f)
	}
	if err = addFile(prefix+".capture.json", filepath.Join(folder, "capture.json")); err != nil {
		return nil, err
	}
	framed := capture.FrameText(r.Text)
	if err = add(prefix+".capture.txt", strings.NewReader(framed)); err != nil {
		return nil, err
	}
	for i, img := range r.Images {
		if err = addFile(fmt.Sprintf("%s-%d%s", prefix, i+1, filepath.Ext(img.Name)), filepath.Join(folder, "images", img.Name)); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// CopyOwner names a chat's capture copies.
func CopyOwner(chat, created string) string {
	sum := sha256.Sum256([]byte(chat + "\x00" + created))
	return fmt.Sprintf("%x", sum[:12])
}

// Only remove the specific link created by this chat, after checking both its
// file identity and original bytes. Keep user replacements and edited files.
func RemoveCopies(workspace, owner string) error {
	if workspace == "" {
		return nil
	}
	dir, err := tools.Resolve(workspace, "attachments")
	if err != nil {
		if _, e := os.Stat(filepath.Join(workspace, "attachments")); os.IsNotExist(e) {
			return nil
		}
		return err
	}
	root, err := os.OpenRoot(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	anchors := filepath.Join(".agentb-index", "capture-"+owner)
	d, err := root.Open(anchors)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer d.Close()
	for {
		entries, err := d.ReadDir(64)
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		for _, entry := range entries {
			digest, name, ok := strings.Cut(entry.Name(), "-")
			if !ok || len(digest) != 64 || !capture.ValidName(name) || !strings.HasPrefix(name, "capture-") {
				continue
			}
			link := filepath.Join(anchors, entry.Name())
			original, e := root.Lstat(link)
			if e != nil {
				return e
			}
			dest, e := root.Lstat(name)
			if e != nil && !os.IsNotExist(e) {
				return e
			}
			if e == nil && original.Mode().IsRegular() && os.SameFile(original, dest) {
				f, e := root.Open(name)
				if e != nil {
					return e
				}
				hash := sha256.New()
				_, e = io.Copy(hash, f)
				e = errors.Join(e, f.Close())
				if e != nil {
					return e
				}
				if fmt.Sprintf("%x", hash.Sum(nil)) == digest {
					if e = root.Remove(name); e != nil {
						return e
					}
				}
			}
			if e = root.Remove(link); e != nil {
				return e
			}
		}
	}
	if err = d.Close(); err != nil {
		return err
	}
	return root.Remove(anchors)
}

func fileSHA256(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}
