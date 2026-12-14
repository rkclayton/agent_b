package web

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

func indexCapture(root string, record capture.Record) error {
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
	return writeCaptureMetadata(path, []byte(capture.FrameText(text.String())))
}

func removeCaptureIndex(root, id string) error {
	err := os.Remove(filepath.Join(root, "index", id+".txt"))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

func (s *Server) restoreCaptureIndex(root string) {
	key := filepath.Join(root, "index")
	stop, ok := s.captureJobs.claim(key)
	if !ok {
		return
	}
	go func() {
		defer s.captureJobs.release(key)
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
				s.agentChangeMu.Lock()
				if err := restoreCaptureIndexEntry(root, id); err != nil {
					log.Print("capture text index entry could not be restored")
				}
				s.agentChangeMu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()
}

func restoreCaptureIndexEntry(root, id string) error {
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
	return indexCapture(root, record)
}
