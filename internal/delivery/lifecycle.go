package delivery

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"harness/internal/session"
)

func (m *Manager) group(row session.ListEntry) string {
	if row.Scratch {
		return "Default"
	}
	if m.FolderLabel != nil {
		return m.FolderLabel(row.Workspace)
	}
	return filepath.Base(row.Workspace)
}

// Follow is called after the registry releases the chat locks. A failed
// rename leaves the old binding usable until the next startup reconciliation.
func (m *Manager) Follow(row session.ListEntry, deleted bool) error {
	folder, err := m.cfg().ResolvedExchangeFolder()
	if err != nil {
		return err
	}
	group := m.group(row)
	row.ID = ChatKey(row.ID, row.Created)
	treeMu.Lock()
	defer treeMu.Unlock()
	r, err := tree(folder, false)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer r.Close()
	h, err := lookup(r, row.ID)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !deleted {
		_, err = place(r, row.ID, group, row.Label)
		return err
	}
	if m.Profile == nil {
		return retire(r, row.ID, h, recycle)
	}
	profile, err := os.OpenRoot(m.Profile())
	if err != nil {
		return err
	}
	defer profile.Close()
	if err = checkedDir(profile, stateDir, true); err != nil {
		return err
	}
	pending := filepath.Join(stateDir, "recycle-"+key(row.ID))
	if err = writeRecord(profile, pending, retirement{row.ID, h.Owner, key(folder)}); err != nil {
		return err
	}
	if err = retire(r, row.ID, h, recycle); err != nil {
		return err
	}
	return profile.Remove(pending)
}

type retirement struct{ ID, Owner, Exchange string }

// Only explicit deletion receipts in the private profile can trigger a retry.
// Missing chats, archives and disconnected drives never imply deletion.
func (m *Manager) RetryRetirements(path string) error {
	folder, err := m.cfg().ResolvedExchangeFolder()
	if err != nil {
		return err
	}
	profile, err := os.OpenRoot(path)
	if err != nil {
		return err
	}
	defer profile.Close()
	if err = checkedDir(profile, stateDir, false); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	entries, err := fs.ReadDir(profile.FS(), stateDir)
	if err != nil {
		return err
	}
	treeMu.Lock()
	defer treeMu.Unlock()
	var problems error
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), "recycle-") {
			continue
		}
		pending := filepath.Join(stateDir, e.Name())
		var note retirement
		if err = readRecord(profile, pending, &note); err != nil {
			problems = errors.Join(problems, err)
			continue
		}
		if note.Exchange != key(folder) || e.Name() != "recycle-"+key(note.ID) {
			continue
		}
		r, err := tree(folder, false)
		if err != nil {
			return err
		}
		h, err := lookup(r, note.ID)
		if err == nil && h.Owner == note.Owner {
			err = retire(r, note.ID, h, recycle)
		}
		r.Close()
		if err == nil || os.IsNotExist(err) {
			err = profile.Remove(pending)
		}
		problems = errors.Join(problems, err)
	}
	return problems
}

func retire(r *os.Root, id string, h home, move func(string) error) error {
	if !owns(r, h) {
		return errors.New("finished directory ownership changed")
	}
	if err := move(filepath.Join(r.Name(), h.Dir)); err != nil {
		return fmt.Errorf("recycle finished files: %w", err)
	}
	if err := r.Remove(homeKey(id)); err != nil {
		return err
	}
	return r.RemoveAll(filepath.Join(stateDir, key(id)))
}
func Count(exchange, id string) (int, error) {
	treeMu.Lock()
	defer treeMu.Unlock()
	r, err := tree(exchange, false)
	if os.IsNotExist(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	defer r.Close()
	h, err := lookup(r, id)
	if os.IsNotExist(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	n := 0
	err = fs.WalkDir(r.FS(), filepath.ToSlash(h.Dir), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && !strings.EqualFold(d.Name(), ownerFile) {
			n++
		}
		return nil
	})
	return n, err
}
