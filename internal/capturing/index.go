package capturing

import (
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"harness/internal/capture"
)

// Index writes record's text where the agent's search finds it.
func Index(root string, record capture.Record) error {
	index := filepath.Join(root, "index")
	if err := os.MkdirAll(index, 0700); err != nil {
		return err
	}
	path := filepath.Join(index, record.ID+".txt")
	if _, err := os.Lstat(path); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	raw, err := os.ReadFile(filepath.Join(root, record.ID, "capture.json"))
	if err != nil {
		return err
	}
	var metadata struct {
		Name string `json:"name"`
	}
	_ = json.Unmarshal(raw, &metadata)
	name := metadata.Name
	if !capture.ValidName(name) {
		name = ""
		if len(record.Images) != 0 {
			name = record.Images[0].Name
		}
	}
	var text strings.Builder
	if name != "" {
		text.WriteString("Name: " + name + "\n")
	}
	text.WriteString("Captured: " + record.CapturedAt.Format(time.RFC3339) + "\n\n")
	text.WriteString(record.Text)
	return WriteMetadata(path, []byte(capture.FrameText(text.String())))
}

// RemoveIndex removes capture id's text from the index.
func RemoveIndex(root, id string) error {
	err := os.Remove(filepath.Join(root, "index", id+".txt"))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// RestoreIndex writes back, in the background, the index entry of every capture in the inbox.
func (c *Captures) RestoreIndex() {
	root := c.Root()
	key := filepath.Join(root, "index")
	stop, ok := c.Jobs.Claim(key)
	if !ok {
		return
	}
	lock := c.deps().Lock
	go func() {
		defer c.Jobs.Release(key)
		dir, err := os.Open(root)
		if err != nil {
			return
		}
		defer dir.Close()
		for {
			entries, err := dir.ReadDir(32)
			for _, entry := range entries {
				select {
				case <-stop:
					return
				default:
				}
				id := entry.Name()
				if !entry.IsDir() || !capture.ValidID(id) {
					continue
				}
				lock.Lock()
				if err := restoreIndexEntry(root, id); err != nil {
					log.Print("capture text index entry could not be restored")
				}
				lock.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()
}

func restoreIndexEntry(root, id string) error {
	folder := filepath.Join(root, id)
	if _, err := os.Stat(filepath.Join(folder, "inbox")); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if _, err := os.Stat(filepath.Join(root, "index", id+".txt")); err == nil {
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(folder, "capture.json"))
	if err != nil {
		return err
	}
	record, err := capture.Decode(raw)
	if err != nil {
		return err
	}
	if record.ID != id {
		return errors.New("capture index id does not match")
	}
	return Index(root, record)
}
