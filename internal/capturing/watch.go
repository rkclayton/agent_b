package capturing

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"harness/internal/capture"
	"harness/internal/phoneaccess"
	"harness/internal/skills"
)

// Settle is how long a watched file must stay unchanged before it is taken.
const Settle = 2 * time.Second

// Cursors are where the folder watch has read each watched folder to, by stage.
type Cursors map[string]*folderCursor

type folderCursor struct {
	*os.File
	candidate os.FileInfo
	observed  time.Time
}

// StartWatch takes settled files from every capture flow's watched folder, once.
func (c *Captures) StartWatch() {
	c.startRouter()
	if c.stopWatch != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	c.stopWatch = func() { cancel(); <-done }
	go func() {
		defer close(done)
		ticker := time.NewTicker(Settle)
		defer ticker.Stop()
		cursors := make(Cursors)
		defer func() {
			for _, cursor := range cursors {
				cursor.Close()
			}
		}()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				if lock := c.deps().Lock; lock.TryLock() {
					c.Scan(ctx, now, cursors)
					lock.Unlock()
				}
			}
		}
	}()
}

// Scan takes at most one settled file from each watched folder.
func (c *Captures) Scan(ctx context.Context, now time.Time, cursors Cursors) {
	root := c.Root()
	current := make(map[string]bool)
	offers := c.deps().Offers
	if offers == nil {
		return
	}
	for _, skill := range offers() {
		if ctx.Err() != nil {
			return
		}
		flow := skill.Capture
		if flow.Folder == "" {
			continue
		}
		hash := sha256.Sum256([]byte(root + "\x00" + skill.Name))
		stage := filepath.Join(flow.Folder, fmt.Sprintf(".agentb-capture-%x", hash[:8]))
		current[stage] = !skill.CapturePaused
		if c.processStaged(root, stage, skill, now) || skill.CapturePaused {
			continue
		}
		cursor := cursors[stage]
		if cursor == nil {
			folder, err := os.Open(flow.Folder)
			if err != nil {
				continue
			}
			cursor = &folderCursor{File: folder}
			cursors[stage] = cursor
		}
		from, err := cursor.settled(flow, now)
		if err != nil {
			cursor.Close()
			delete(cursors, stage)
		}
		if from == "" || !captureArchiveDir(stage) {
			continue
		}
		id := capture.NewID()
		claimed := filepath.Join(stage, id)
		if os.Mkdir(claimed, 0700) != nil {
			continue
		}
		if os.Rename(from, filepath.Join(claimed, filepath.Base(from))) != nil {
			_ = os.Remove(claimed)
			continue
		}
		c.processStaged(root, stage, skill, now)
	}
	for key, cursor := range cursors {
		if !current[key] {
			cursor.Close()
			delete(cursors, key)
		}
	}
}

func (cursor *folderCursor) settled(flow *skills.CaptureFlow, now time.Time) (string, error) {
	if previous := cursor.candidate; previous != nil {
		name := filepath.Join(flow.Folder, previous.Name())
		info, err := os.Lstat(name)
		if err == nil && info.Mode().IsRegular() && os.SameFile(previous, info) &&
			info.ModTime().Equal(previous.ModTime()) && info.Size() == previous.Size() &&
			now.Sub(cursor.observed) >= Settle && now.Sub(info.ModTime()) >= Settle {
			cursor.candidate = nil
			return name, nil
		}
		cursor.candidate = nil
	}
	for range 64 {
		entries, err := cursor.ReadDir(1)
		if err != nil {
			return "", err
		}
		entry := entries[0]
		kind, _ := folderKind(entry.Name())
		if kind == "" || !capture.ValidName(entry.Name()) || !entry.Type().IsRegular() || len(flow.Kinds) > 0 && !slices.Contains(flow.Kinds, kind) {
			continue
		}
		if info, err := entry.Info(); err == nil && info.Mode().IsRegular() {
			cursor.candidate, cursor.observed = info, now
			return "", nil
		}
	}
	return "", nil
}

func readCaptureStage(path string, limit int) ([]os.DirEntry, error) {
	folder, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer folder.Close()
	entries, err := folder.ReadDir(limit)
	if errors.Is(err, io.EOF) {
		err = nil
	}
	return entries, err
}

// Resume a claimed file by capture ID. The job receipt takes precedence over
// staging, so a crash between submitting a job and archiving cannot rerun it.
func (c *Captures) processStaged(root, stage string, skill skills.Skill, now time.Time) bool {
	stageInfo, err := os.Lstat(stage)
	if os.IsNotExist(err) {
		return false
	}
	if err != nil || !stageInfo.IsDir() {
		return true
	}
	entries, err := readCaptureStage(stage, 16)
	if err != nil {
		return true
	}
	for _, dir := range entries {
		id := dir.Name()
		if !dir.IsDir() || !capture.ValidID(id) {
			continue
		}
		claimed := filepath.Join(stage, id)
		files, err := readCaptureStage(claimed, 2)
		if err != nil {
			return true
		}
		if len(files) == 0 {
			_ = os.Remove(claimed)
			continue
		}
		if len(files) != 1 || !files[0].Type().IsRegular() || !capture.ValidName(files[0].Name()) {
			return true
		}
		source := filepath.Join(claimed, files[0].Name())
		storage := filepath.Join(root, id)
		job, err := ReadJob(storage)
		if err == nil {
			if !job.Terminal() && !c.Jobs.Contains(storage) {
				c.Recover(storage, &job)
			}
			if job.Terminal() {
				archiveCaptureFile(skill.Capture.Folder, source, id, job.View.Status)
			}
			return true
		}
		if !os.IsNotExist(err) || skill.CapturePaused {
			return true
		}
		if info, err := files[0].Info(); err != nil || now.Sub(info.ModTime()) < Settle {
			return true
		}
		route := capture.Destination{Flow: skill.Capture.Name}
		record, err := storeWatchedCapture(root, id, source, route)
		if err != nil {
			if errors.Is(err, capture.ErrInvalid) {
				archiveCaptureFile(skill.Capture.Folder, source, id, "failed")
			}
			return true
		}
		if Index(root, record) == nil {
			c.StartJob("", record, route)
		}
		return true
	}
	return false
}

func captureArchiveDir(path string) bool {
	err := os.Mkdir(path, 0700)
	if err == nil {
		return true
	}
	dir, err := os.Lstat(path)
	return err == nil && dir.IsDir()
}

func archiveCaptureFile(folder, source, id, status string) {
	archive := filepath.Join(folder, status)
	if !captureArchiveDir(archive) {
		return
	}
	target := filepath.Join(archive, filepath.Base(source))
	if existing, err := os.Lstat(target); err == nil {
		info, _ := os.Lstat(source)
		if info != nil && os.SameFile(existing, info) {
			_ = os.Remove(source)
			_ = os.Remove(filepath.Dir(source))
			return
		}
		target = filepath.Join(archive, id+filepath.Ext(source))
	}
	if err := os.Link(source, target); err == nil || os.IsExist(err) && sameCaptureFile(source, target) {
		if os.Remove(source) == nil {
			_ = os.Remove(filepath.Dir(source))
		}
	}
}

func sameCaptureFile(source, target string) bool {
	first, e1 := os.Lstat(source)
	second, e2 := os.Lstat(target)
	return e1 == nil && e2 == nil && os.SameFile(first, second)
}

func folderKind(name string) (string, string) {
	media := strings.Split(mime.TypeByExtension(strings.ToLower(filepath.Ext(name))), ";")[0]
	switch {
	case strings.HasPrefix(media, "image/"):
		return "image", media
	case media == "application/pdf":
		return "pdf", media
	case strings.HasPrefix(media, "text/"):
		return "text", media
	}
	return "", ""
}

func storeWatchedCapture(root, id, path string, route capture.Destination) (capture.Record, error) {
	file, err := os.Open(path)
	if err != nil {
		return capture.Record{}, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return capture.Record{}, err
	}
	name := filepath.Base(path)
	kind, media := folderKind(name)
	if kind == "" || !info.Mode().IsRegular() || info.Size() > phoneaccess.TransferLimit {
		return capture.Record{}, capture.ErrInvalid
	}
	record := capture.Record{V: 1, ID: id, CapturedAt: info.ModTime().UTC(), Source: capture.Source{Device: "folder", Engine: "watch"}}
	var payload io.Reader = file
	size := info.Size()
	if kind == "text" {
		text, err := io.ReadAll(io.LimitReader(file, capture.MaxRecordBytes/4+1))
		if err != nil {
			return capture.Record{}, err
		}
		if len(text) > capture.MaxRecordBytes/4 {
			return capture.Record{}, capture.ErrInvalid
		}
		record.Text = string(text)
		record.Pages = []capture.Page{{Text: record.Text}}
		record.Images = []capture.Image{}
		size = 0
	} else {
		hash := sha256.New()
		if _, err = io.CopyN(hash, file, size); err != nil {
			return capture.Record{}, err
		}
		if _, err = file.Seek(0, io.SeekStart); err != nil {
			return capture.Record{}, err
		}
		record.Pages = []capture.Page{{Image: name}}
		record.Images = []capture.Image{{Name: name, Bytes: size, SHA256: fmt.Sprintf("%x", hash.Sum(nil)), MediaType: media}}
	}
	raw, err := json.Marshal(record)
	if err != nil {
		return capture.Record{}, err
	}
	var header [4]byte
	binary.BigEndian.PutUint32(header[:], uint32(len(raw)))
	stored, _, err := capture.Store(root, id, io.MultiReader(bytes.NewReader(header[:]), bytes.NewReader(raw), payload), int64(4+len(raw))+size, route)
	return stored, err
}
