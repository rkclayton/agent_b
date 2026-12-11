package web

import (
	"harness/internal/session"
	"strings"
	"testing"

	"harness/internal/events"
	"harness/internal/tools"
)

func TestCaptureDerivedFileFeedsTableAndSummary354(t *testing.T) {
	server, registry, writers, _, cfg, root := consoleServer(t)
	defer writers.Close()
	server.bus.SetSink(nil)
	server.bus.SetDurableSink(writers.WriteRecord, server.projector.Apply, server.projector.MarkStale)
	chat, err := registry.Create("fixture", "coder", root)
	if err != nil {
		t.Fatal(err)
	}
	writer := tools.NewWriteFile(tools.NewFileCoordinator(session.NewWorkspaceRegistry(), nil, server.bus))
	if _, err = writer.Call(t.Context(), chat, map[string]any{"path": "totals.json", "content": `[{"total":7},{"total":5}]`}); err != nil {
		t.Fatal(err)
	}
	args := map[string]any{"path": "totals.json", "visualization_only": true}
	read := tools.NewFileIdentity(nil).Wrap(tools.NewReadFile(cfg.Tools.ReadFile))
	value, err := read.Call(t.Context(), chat, args)
	if err != nil {
		t.Fatal(err)
	}
	const id = "fixture-read"
	server.bus.Publish(events.New(events.ToolCallEvent, chat.ID, "r1", map[string]any{"call_id": id, "name": "read_file", "args": args}))
	server.bus.Publish(events.New(events.ToolResult, chat.ID, "r1", map[string]any{"call_id": id, "name": "read_file", "ok": true, "preview": value}))
	view := tools.NewVisualization(server.VisualizationSource)
	table := view.CallDetailed(t.Context(), chat, map[string]any{"view": "table", "result_id": id, "fields": []any{"total"}})
	if table.Err != nil || table.Metadata["visualization"] == nil {
		t.Fatalf("table: %+v", table)
	}
	summary := view.CallDetailed(t.Context(), chat, map[string]any{"view": "summary", "result_id": id, "value": "total", "aggregate": "sum"})
	if summary.Err != nil || !strings.Contains(summary.Content, "Total 12") {
		t.Fatalf("summary: %+v", summary)
	}
}
