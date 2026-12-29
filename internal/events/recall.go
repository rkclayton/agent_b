package events

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"
)

// VisitChatMessages reads the retained journal once in append order. A request
// for an older tool result still sees its original body after compaction.
func (w *Writers) VisitChatMessages(ctx context.Context, id string, visit func(Message, time.Time)) error {
	if !filepath.IsLocal(id) || filepath.Base(id) != id || id == "." {
		return os.ErrInvalid
	}
	f, err := os.Open(filepath.Join(w.ChatDir(), id+".jsonl"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 64<<10)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		line, err := r.ReadSlice('\n')
		if err == bufio.ErrBufferFull {
			prefix := bytes.Clone(line)
			rest, e := r.ReadBytes('\n')
			line, err = append(prefix, rest...), e
		}
		if err != nil && err != io.EOF {
			return err
		}
		if bytes.Contains(line, []byte(MessageAppended)) {
			var row struct {
				Type, TS  string
				SessionID string `json:"session_id"`
				Data      MessageAppendData
			}
			if e := json.Unmarshal(line, &row); e != nil {
				return e
			}
			if row.Type == MessageAppended && row.SessionID == id {
				timestamp, _ := time.Parse(time.RFC3339Nano, row.TS)
				visit(row.Data.Message, timestamp)
				if row.Data.Reply != nil {
					visit(*row.Data.Reply, timestamp)
				}
			}
		}
		if err == io.EOF {
			return nil
		}
	}
}
