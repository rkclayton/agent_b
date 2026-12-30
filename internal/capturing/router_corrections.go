package capturing

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"harness/internal/capture"
)

func recordRouteCorrection(root, folder string, mutation *routeMutation) error {
	if mutation.Change.Action != "correct" {
		return nil
	}
	draft := mutation.After.Draft
	if !capture.ValidName(draft.Skill + ".jsonl") {
		return errors.New("the correction skill name is unavailable")
	}
	const auditMode = 0600
	dir := filepath.Join(root, "corrections")
	counts := filepath.Join(root, "router-correction-counts")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if err := os.MkdirAll(counts, 0700); err != nil {
		return err
	}
	key := sha256.Sum256([]byte(draft.Skill + "\x00" + draft.Hash + "\x00" + mutation.Change.Field))
	counter := filepath.Join(counts, fmt.Sprintf("%x", key))
	file, err := os.OpenFile(filepath.Join(dir, draft.Skill+".jsonl"), os.O_CREATE|os.O_RDWR|os.O_APPEND, auditMode)
	if err != nil {
		return err
	}
	defer file.Close()
	stat, err := file.Stat()
	if err != nil {
		return err
	}
	if mutation.CorrectionOffset == nil {
		var count int64
		if raw, err := os.ReadFile(counter); err == nil {
			count, err = strconv.ParseInt(string(raw), 10, 64)
			if err != nil {
				return err
			}
		} else if !os.IsNotExist(err) {
			return err
		}
		offset := stat.Size()
		mutation.CorrectionOffset, mutation.CorrectionCount = &offset, count+1
		if err := saveRouteMutation(folder, mutation); err != nil {
			return err
		}
	}
	entry := map[string]any{"at": mutation.At, "capture_id": mutation.Change.ID, "operation": mutation.ID,
		"who": mutation.Who, "skill": draft.Skill, "skill_hash": draft.Hash, "field": mutation.Change.Field,
		"before": mutation.Before.Draft.Fields.Values[mutation.Change.Field], "after": draft.Fields.Values[mutation.Change.Field],
		"count": mutation.CorrectionCount}
	line, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	offset := *mutation.CorrectionOffset
	written := min(stat.Size()-offset, int64(len(line)))
	if written < 0 {
		return errors.New("the corrections log was shortened")
	}
	if written > 0 {
		previous := make([]byte, written)
		if _, err := file.ReadAt(previous, offset); err != nil || !bytes.Equal(previous, line[:written]) {
			return errors.New("the corrections log changed")
		}
	}
	if written < int64(len(line)) {
		if _, err := file.Write(line[written:]); err != nil {
			return err
		}
	}
	if err := file.Sync(); err != nil {
		return err
	}
	return WriteMetadata(counter, []byte(strconv.FormatInt(mutation.CorrectionCount, 10)))
}
