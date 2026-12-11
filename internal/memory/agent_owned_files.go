package memory

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// OwnedAgentFiles excludes user, folder and shared layers even when those
// are the layers the agent normally reads and writes.
type OwnedAgentFiles struct {
	root    string
	Notes   int
	Records int
	files   []ownedAgentFile
}
type ownedAgentFile struct {
	path           string
	size, modified int64
	digest         [sha256.Size]byte
	record         bool
}

var recordFilename = regexp.MustCompile("^[0-9a-f]{64}\\.txt$")

func (m *Manager) OwnedAgentFiles(id string) (OwnedAgentFiles, error) {
	root := m.Dir()
	note := m.AgentPath(id)
	if note == "" {
		return OwnedAgentFiles{}, errors.New("agent data owner unavailable")
	}
	dirs := []string{m.recordsDir(id), note + ".records"}
	m.mu.Lock()
	defer m.mu.Unlock()
	owned := OwnedAgentFiles{root: root}
	if err := owned.inspect(root, note, false); err != nil {
		return owned, err
	}
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return owned, err
		}
		for _, e := range entries {
			if !recordFilename.MatchString(e.Name()) {
				continue
			}
			if err := owned.inspect(root, filepath.Join(dir, e.Name()), true); err != nil {
				return owned, err
			}
		}
	}
	return owned, nil
}
func (o *OwnedAgentFiles) inspect(root, path string, record bool) error {
	stat, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	actual, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(root, path)
	if err != nil || !filepath.IsLocal(rel) || filepath.Clean(actual) != filepath.Join(realRoot, rel) || !stat.Mode().IsRegular() {
		return errors.New("agent data does not resolve to its own regular file")
	}
	digest, err := ownedFileDigest(path)
	if err != nil {
		return err
	}
	if record {
		o.Records++
	} else {
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, line := range strings.Split(normalize(string(data)), "\n") {
			if strings.TrimSpace(line) != "" {
				o.Notes++
			}
		}
	}
	o.files = append(o.files, ownedAgentFile{path: path, digest: digest, size: stat.Size(), modified: stat.ModTime().UnixNano(), record: record})
	return nil
}
func ownedFileDigest(path string) ([sha256.Size]byte, error) {
	var result [sha256.Size]byte
	f, err := os.Open(path)
	if err != nil {
		return result, err
	}
	defer f.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, f); err != nil {
		return result, err
	}
	copy(result[:], hash.Sum(nil))
	return result, nil
}
func (o OwnedAgentFiles) Fingerprint() string {
	digest := sha256.New()
	for _, f := range o.files {
		fmt.Fprintf(digest, "%q %d %d %x\n", f.path, f.size, f.modified, f.digest)
	}
	return fmt.Sprintf("%x", digest.Sum(nil))
}
func (m *Manager) DeleteOwnedAgentFiles(shown OwnedAgentFiles) (notes, records int, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(shown.files) == 0 {
		return 0, 0, nil
	}
	root, err := os.OpenRoot(shown.root)
	if err != nil {
		return 0, 0, err
	}
	defer root.Close()
	for _, f := range shown.files {
		rel, relErr := filepath.Rel(shown.root, f.path)
		if relErr != nil || !filepath.IsLocal(rel) {
			return notes, records, errors.New("agent data location changed")
		}
		info, readErr := root.Lstat(rel)
		if readErr != nil || !info.Mode().IsRegular() || info.Size() != f.size || info.ModTime().UnixNano() != f.modified {
			return notes, records, errors.New("agent data changed or is inaccessible")
		}
		actual, resolveErr := filepath.EvalSymlinks(f.path)
		realRoot, rootErr := filepath.EvalSymlinks(shown.root)
		if resolveErr != nil || rootErr != nil || filepath.Clean(actual) != filepath.Join(realRoot, rel) {
			return notes, records, errors.New("agent data location changed")
		}
		digest, err := ownedFileDigest(f.path)
		if err != nil || digest != f.digest {
			return notes, records, errors.New("agent data changed or is inaccessible")
		}
		if err := root.Remove(rel); err != nil {
			return notes, records, err
		}
		if !f.record {
			notes = shown.Notes
			continue
		}
		records++
		rowDir := filepath.Join(filepath.Dir(rel), "index")
		info, dirErr := root.Lstat(rowDir)
		if errors.Is(dirErr, fs.ErrNotExist) {
			continue
		}
		if dirErr != nil || !info.IsDir() {
			return notes, records, errors.New("record index is inaccessible")
		}
		row := filepath.Join(rowDir, filepath.Base(rel))
		if err := root.Remove(row); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return notes, records, err
		}
	}
	return notes, records, nil
}
