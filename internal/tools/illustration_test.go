package tools

import (
	"context"
	"encoding/xml"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/session"
)

func TestOfflineImageProducesAnEditableIllustration37e(t *testing.T) {
	root := t.TempDir()
	chat := &session.Session{ID: "fixture", Workspace: root}
	tool := NewImage()
	for _, fixture := range []struct {
		kind, subject, caption string
		labels                 []string
	}{
		{kind: "sky", caption: "Cloudy sky"},
		{kind: "animal", subject: "fish", caption: "A fish"},
		{kind: "animal", subject: "axolotl", caption: "Axolotl"},
		{kind: "network", caption: "Fixture network", labels: []string{"Router", "Laptop", "<script>alert(1)</script>"}},
	} {
		t.Run(fixture.caption, func(t *testing.T) {
			start := time.Now()
			result := tool.CallDetailed(t.Context(), chat, map[string]any{"description": fixture.caption,
				"scene": map[string]any{"kind": fixture.kind, "subject": fixture.subject, "caption": fixture.caption, "labels": fixture.labels}})
			if result.Err != nil {
				t.Fatal(result.Err)
			}
			files := result.Metadata["files"].([]any)
			artifact := files[0].(map[string]any)
			name := artifact["path"].(string)
			if artifact["kind"] != "illustration" || artifact["mime"] != "image/svg+xml" || artifact["editable"] != true {
				t.Fatalf("artifact metadata: %+v", artifact)
			}
			path := filepath.Join(root, name)
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if len(raw) > 8192 || strings.Contains(string(raw), "<script>") || strings.Contains(string(raw), `href="http`) {
				t.Fatalf("unexpected illustration content or size: %d bytes", len(raw))
			}
			if err := xml.Unmarshal(raw, new(struct{})); err != nil {
				t.Fatal(err)
			}
			t.Logf("rendered %d bytes in %s", len(raw), time.Since(start))
			edit := tool.CallDetailed(t.Context(), chat, map[string]any{"description": "Use sunset colors", "pictures": []any{name},
				"scene": map[string]any{"palette": "sunset"}})
			if edit.Err != nil {
				t.Fatal(edit.Err)
			}
			editPath := edit.Metadata["files"].([]any)[0].(map[string]any)["path"].(string)
			scene, err := readIllustration(filepath.Join(root, editPath))
			if err != nil || editPath == name || scene.Palette != "sunset" || scene.Subject != fixture.subject || scene.Caption != fixture.caption {
				t.Fatalf("edit did not preserve prior scene: %+v %v", scene, err)
			}
		})
	}
}

func TestImageReadinessAndFallbackRespectFailureBoundaries37e(t *testing.T) {
	scene := map[string]any{"kind": "sky"}
	for _, fixture := range []struct {
		name                string
		status              int
		automatic, fallback bool
		reason              string
	}{
		{"unsupported", http.StatusNotFound, true, true, "unsupported"},
		{"denied", http.StatusForbidden, true, false, "denied"},
		{"forced", http.StatusNotFound, false, false, "unsupported"},
		{"unreachable", 0, true, true, "unreachable"},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			tool, chat, server := imageToolFixture(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(fixture.status)
			}))
			if fixture.status == 0 {
				server.Close()
			} else {
				defer server.Close()
			}
			cfg := tool.config()
			if !fixture.automatic {
				cfg.Images.Connection = cfg.Connections[0].ID
				tool.Configure(cfg)
			}
			health := &ImageHealth{}
			tool.SetHealth(health)
			decision := config.DecideImage(cfg, true, chat.ConnectionID)
			if state := health.Status(cfg, decision); state.State != "untested" {
				t.Fatalf("configured route was assumed healthy: %+v", state)
			}
			out := tool.CallDetailed(t.Context(), chat, map[string]any{"description": "Cloudy sky", "scene": scene})
			if (out.Err == nil) != fixture.fallback || out.Metadata["image_provider_reason"] != fixture.reason {
				t.Fatalf("provider outcome %+v", out)
			}
			expect := "unavailable"
			if fixture.fallback {
				expect = "illustration"
			}
			if state := health.Status(cfg, decision); state.State != expect || state.Reason != fixture.reason {
				t.Fatalf("effective readiness %+v", state)
			}
			cfg.Connections[0].Model = "changed-model"
			if state := health.Status(cfg, config.DecideImage(cfg, true, chat.ConnectionID)); state.State != "untested" {
				t.Fatalf("model inherited stale readiness: %+v", state)
			}
			stopped, cancel := context.WithCancel(context.Background())
			cancel()
			if out := tool.CallDetailed(stopped, chat, map[string]any{"description": "Cloudy sky", "scene": scene}); out.Err == nil {
				t.Fatal("fallback ran after Stop")
			}
		})
	}
}
