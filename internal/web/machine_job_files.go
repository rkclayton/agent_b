package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"harness/internal/attachment"
	"harness/internal/broker"
	"harness/internal/events"
	"harness/internal/phoneaccess"
	"harness/internal/session"
)

var errJobFile = errors.New("job attachment failed validation")

func (s *Server) jobFileLimit() int64 {
	return min(int64(phoneaccess.TransferLimit), s.ConfigSnapshot().Tools.Attachments.MaxBytes)
}
func jobNameOK(name string) bool {
	safe, err := attachment.SanitizeName(name)
	return err == nil && safe == name && phoneaccess.FileName(name) && attachment.Classify(name) != attachment.ZIP && !strings.HasPrefix(strings.ToLower(name), ".agentb-")
}

// Keep paths local. The wire carries only a basename and content digest.
// OpenRoot also prevents a changed symlink from redirecting a retry.
func (s *Server) jobSources(chat *session.Session, names []string) ([]string, []machinePart, error) {
	if len(names) == 0 {
		return nil, nil, nil
	}
	if len(names) > 8 {
		return nil, nil, errJobFile
	}
	root, err := os.OpenRoot(chat.Workspace)
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	var paths []string
	var parts []machinePart
	for _, name := range names {
		if filepath.IsAbs(name) {
			name, err = filepath.Rel(chat.Workspace, name)
			if err != nil {
				return nil, nil, err
			}
		}
		base := filepath.Base(name)
		if !filepath.IsLocal(name) || !jobNameOK(base) {
			return nil, nil, errJobFile
		}
		info, err := root.Stat(name)
		if err != nil || !info.Mode().IsRegular() || info.Size() > s.jobFileLimit() {
			return nil, nil, errJobFile
		}
		file, err := root.Open(name)
		if err != nil {
			return nil, nil, err
		}
		hash := sha256.New()
		size, err := io.Copy(hash, io.LimitReader(file, info.Size()+1))
		file.Close()
		if err != nil || size != info.Size() {
			return nil, nil, errJobFile
		}
		paths = append(paths, name)
		parts = append(parts, machinePart{URL: "urn:sha256:" + hex.EncodeToString(hash.Sum(nil)), Filename: base, Media: "application/octet-stream"})
	}
	return paths, parts, nil
}

func (s *Server) transmitJob(p *jobPipe, j agentJobRecord) error {
	if !p.allowed() || j.Cross.Peer != p.peer || j.Cross.Roster != p.roster {
		return errMachineOff
	}
	if err := p.emit(j.Cross.Frame); err != nil {
		return err
	}
	if len(j.Cross.Paths) == 0 {
		return nil
	}
	chat, ok := s.registry.Get(j.To)
	if !ok {
		return errJobFile
	}
	root, err := os.OpenRoot(chat.Workspace)
	if err != nil {
		return err
	}
	defer root.Close()
	for i, path := range j.Cross.Paths {
		if !p.direct() {
			return broker.ErrDirectRouteRequired
		}
		file, err := root.Open(path)
		if err != nil {
			return err
		}
		err = sendJobFile(p, file, j.Mail.JobID, i, s.jobFileLimit())
		file.Close()
		if err != nil {
			return err
		}
	}
	return nil
}
func sendJobFile(p *jobPipe, file *os.File, id string, i int, limit int64) error {
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return errJobFile
	}
	buf := make([]byte, phoneaccess.ChunkSize)
	for offset := int64(0); ; {
		n, err := io.ReadFull(file, buf[:min(int64(len(buf)), info.Size()-offset)])
		if err != nil {
			return err
		}
		end := offset+int64(n) == info.Size()
		if err := p.emit(machineFrame{Op: "chunk", ID: id, Index: i, Offset: offset, Data: buf[:n], End: end}); err != nil {
			return err
		}
		if end {
			return nil
		}
		offset += int64(n)
	}
}

// A restarted transfer replays from offset zero. Only a verified file is
// published under its final name. Never follow a peer-supplied path.
func (s *Server) acceptJobChunk(ctx context.Context, j agentJobRecord, f machineFrame) (events.Attachment, bool, error) {
	var empty events.Attachment
	parts := j.Cross.Frame.parts()
	if f.Index >= len(parts) || f.Index != len(j.Files) || f.Offset+int64(len(f.Data)) > s.jobFileLimit() {
		return empty, false, errJobFile
	}
	part := parts[f.Index]
	chat, ok := s.registry.Get(j.To)
	if !ok || !jobNameOK(part.Filename) {
		return empty, false, errJobFile
	}
	root, err := os.OpenRoot(chat.Workspace)
	if err != nil {
		return empty, false, err
	}
	defer root.Close()
	dir := filepath.Join("received", f.ID)
	if err = root.MkdirAll(dir, 0700); err != nil {
		return empty, false, err
	}
	tmp := filepath.Join(dir, fmt.Sprintf(".agentb-%d.partial", f.Index))
	flags := os.O_WRONLY | os.O_APPEND
	if f.Offset == 0 {
		if err = root.Remove(tmp); err != nil && !os.IsNotExist(err) {
			return empty, false, err
		}
		flags |= os.O_CREATE | os.O_EXCL
	} else if info, err := root.Lstat(tmp); err != nil || !info.Mode().IsRegular() || info.Size() != f.Offset {
		return empty, false, errJobFile
	}
	file, err := root.OpenFile(tmp, flags, 0600)
	if err != nil {
		return empty, false, err
	}
	_, err = file.Write(f.Data)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil || !f.End {
		return empty, false, err
	}
	data, err := root.ReadFile(tmp)
	if err != nil || int64(len(data)) != f.Offset+int64(len(f.Data)) || fmt.Sprintf("urn:sha256:%x", sha256.Sum256(data)) != part.URL {
		return empty, false, errJobFile
	}
	response := s.storeAttachment(caller{ctx: ctx}, chat.ID, "", part.Filename, data, false)
	stored, ok := response.body.(attachmentResponse)
	if !ok {
		return empty, false, errJobFile
	}
	dest := filepath.Join(dir, part.Filename)
	if info, err := root.Lstat(dest); err == nil {
		if !info.Mode().IsRegular() {
			return empty, false, errJobFile
		}
		previous, err := root.ReadFile(dest)
		if err != nil || sha256.Sum256(previous) != sha256.Sum256(data) {
			return empty, false, errJobFile
		}
		if err = root.Remove(tmp); err != nil {
			return empty, false, err
		}
	} else if !os.IsNotExist(err) {
		return empty, false, err
	} else if err = root.Rename(tmp, dest); err != nil {
		return empty, false, err
	}
	if err := root.Chmod(dest, 0400); err != nil {
		return empty, false, err
	}
	receipt, _ := json.Marshal(map[string]any{"sender": j.Cross.Peer, "received": time.Now().UTC(), "sha256": strings.TrimPrefix(part.URL, "urn:sha256:"), "file": part.Filename})
	receiptPath := filepath.Join(dir, fmt.Sprintf(".agentb-%d.json", f.Index))
	if err := root.Remove(receiptPath); err != nil && !os.IsNotExist(err) {
		return empty, false, err
	}
	out, err := root.OpenFile(receiptPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0400)
	if err != nil {
		return empty, false, err
	}
	_, err = out.Write(receipt)
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	return stored.Attachment, true, err
}
