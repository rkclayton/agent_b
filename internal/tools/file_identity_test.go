package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/session"
)

type descriptionTestTool struct{ name string }

func (t descriptionTestTool) Name() string         { return t.name }
func (descriptionTestTool) Description() string    { return "file tool" }
func (descriptionTestTool) Schema() map[string]any { return map[string]any{"type": "object"} }
func (descriptionTestTool) Call(context.Context, *session.Session, map[string]any) (string, error) {
	return "", nil
}

func TestFileIdentityDisabledUsesOperatorOSReachWithoutIdentityCard(t *testing.T) {
	root := t.TempDir()
	workspace := filepath.Join(root, "workspace")
	external := filepath.Join(root, "external")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(external, 0o755); err != nil {
		t.Fatal(err)
	}
	identity := NewFileBoundary()
	cfg := config.Defaults(workspace)

	identity.Configure(cfg)
	detail := identity.Wrap(NewListDir(cfg.Tools.ListDir)).(DetailedTool).CallDetailed(
		context.Background(), &session.Session{Workspace: workspace, LastSeen: map[string]time.Time{}}, map[string]any{"path": external},
	)
	if detail.Err != nil || detail.OperatorOverrideReason != "" {
		t.Fatalf("detail=%+v", detail)
	}
}

func TestSkillDraftAliasWritesToOperatorFolderWithoutOutsideCard2xo(t *testing.T) {
	root, workspace, operatorRoot := t.TempDir(), t.TempDir(), t.TempDir()
	identity := NewFileBoundary()
	cfg := config.Defaults(workspace)

	identity.Configure(cfg)
	coordinator := NewFileCoordinator(session.NewWorkspaceRegistry(), func(string) string { return "chat" }, events.NewBus())
	tool := identity.Wrap(NewWriteFile(coordinator)).(DetailedTool)
	chat := &session.Session{ID: "chat", Workspace: workspace, OperatorRoot: operatorRoot, LastSeen: map[string]time.Time{}}
	detail := tool.CallDetailed(context.Background(), chat, map[string]any{"path": `~\Agent_b\skills\demo\SKILL.md`, "content": "draft\n"})
	if detail.Err != nil || detail.OperatorOverrideReason != "" {
		t.Fatalf("detail=%+v", detail)
	}
	data, err := os.ReadFile(filepath.Join(operatorRoot, "skills", "demo", "SKILL.md"))
	if err != nil || string(data) != "draft\n" {
		t.Fatalf("data=%q err=%v", data, err)
	}
	if _, err := os.Stat(filepath.Join(root, "skills", "demo", "SKILL.md")); err == nil {
		t.Fatal("draft landed outside operator root")
	}
}

func TestFileToolDescriptionsNeverExposeIdentity2kc(t *testing.T) {
	workspace := t.TempDir()
	identity := NewFileBoundary()
	cfg := config.Defaults(workspace)

	names := []string{"read_file", "list_dir", "write_file", "edit_file", "search_text", "find_files"}
	items := make([]Tool, 0, len(names))
	enabled := make(map[string]bool, len(names))
	for _, name := range names {
		items = append(items, identity.Wrap(descriptionTestTool{name: name}))
		enabled[name] = true
	}
	registry := New(items...)
	identity.Configure(cfg)
	off, err := json.Marshal(registry.Schemas(enabled))
	if err != nil {
		t.Fatal(err)
	}

	registry.Configure(cfg)
	on, err := json.Marshal(registry.Schemas(enabled))
	if err != nil {
		t.Fatal(err)
	}
	if string(on) != string(off) || strings.Contains(strings.ToLower(string(on)), "identity") {
		t.Fatalf("enabled split schema=%s", on)
	}

	registry.Configure(cfg)
	again, err := json.Marshal(registry.Schemas(enabled))
	if err != nil {
		t.Fatal(err)
	}
	if string(again) != string(off) {
		t.Fatalf("disabled schema did not return byte-identically: before=%s after=%s", off, again)
	}
}
