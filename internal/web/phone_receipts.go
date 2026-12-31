package web

import (
	"context"
	"slices"
	"sync/atomic"

	"harness/internal/events"
	"harness/internal/projection"
)

func phoneLive(row projection.Snapshot) bool {
	switch row.Run.Status {
	case "running", "queued", "stopping", "paused", "waiting":
		return true
	}
	return row.PendingApproval != nil
}

func phoneListSnapshot(sessions map[string]projection.Snapshot, folders []string, paths map[string]string, next string) map[string]any {
	data := map[string]any{"folders": folders, "folder_paths": paths, "total": len(sessions), "next": listOrNone(next)}
	live := make([]string, 0)
	for id, row := range sessions {
		if row.Stale {
			return data
		}
		if phoneLive(row) {
			live = append(live, id)
		}
	}
	slices.Sort(live)
	data["live"] = live
	return data
}

// Only the stream goroutine owns candidate snapshots. The broker reader
// acknowledges parts without retaining a snapshot, map or connection.
// Unknown delivery, including a missing part, means a fresh row next join.
type phoneReceipt struct {
	pending  *atomic.Int64
	snapshot projection.Snapshot
}

type phoneReceipts map[string]*phoneReceipt

func (r phoneReceipts) track(id string) { r[id] = &phoneReceipt{pending: new(atomic.Int64)} }

func (r phoneReceipts) remember(row projection.Snapshot) {
	if receipt := r[row.ID]; receipt != nil {
		receipt.snapshot = row
	}
}

func (r phoneReceipts) finish(resume map[string]projection.Snapshot) {
	if resume == nil {
		return
	}
	clear(resume)
	for id, receipt := range r {
		if receipt.pending.Load() == 0 && receipt.snapshot.ID != "" {
			resume[id] = receipt.snapshot
		}
	}
}

func (r phoneReceipts) forUnit(unit map[string]any) *phoneReceipt {
	switch data := unit["data"].(type) {
	case projection.Patch:
		return r[data.SessionID]
	case projection.Snapshot:
		return r[data.ID]
	case events.Event:
		if data.Type == events.ChatListPatch {
			body, _ := data.Data.(map[string]any)
			row, _ := body["session"].(map[string]any)
			id, _ := row["id"].(string)
			return r[id]
		}
	}
	return nil
}

type acknowledgingDevice interface {
	DeliverWithAck(context.Context, []byte, func()) error
}

type phonePartSink struct {
	ctx     context.Context
	device  deviceSink
	receipt *phoneReceipt
}

func (s phonePartSink) Deliver(part []byte) error {
	if device, ok := s.device.(acknowledgingDevice); ok {
		var ack func()
		if s.receipt != nil {
			count := s.receipt.pending
			count.Add(1)
			ack = func() { count.Add(-1) }
		}
		return device.DeliverWithAck(s.ctx, part, ack)
	}
	// A synchronous in-process sink completes the delivery on return.
	return s.device.Deliver(part)
}
