package tools

import (
	"bytes"
	"context"
	"encoding/xml"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"harness/internal/config"
	"harness/internal/session"
)

func fixtureRaster(_ context.Context, _ string, w, h int) ([]byte, error) {
	var out bytes.Buffer
	err := png.Encode(&out, image.NewRGBA(image.Rect(0, 0, w, h)))
	return out.Bytes(), err
}

func TestOfflineImageSanitizesAndSavesEditableSVGAndPNG39k(t *testing.T) {
	root := t.TempDir()
	chat := &session.Session{ID: "fixture", Workspace: root}
	tool := NewImage()
	tool.SetRasterizer(fixtureRaster)
	sketch := `<svg viewBox="0 0 96 64" onload="alert(2)"><script>alert(1)</script><use href="https://fixture.test/external"/><ab-icon name="server" width="28" height="28"/><circle cx="40" cy="40" r="5"/></svg>`
	out := tool.CallDetailed(t.Context(), chat, map[string]any{"description": "Draw a server", "svg": sketch, "size": "96x64"})
	if out.Err != nil {
		t.Fatal(out.Err)
	}
	files := out.Metadata["files"].([]any)
	if len(files) != 2 {
		t.Fatalf("files: %+v", files)
	}
	svg := files[0].(map[string]any)["path"].(string)
	body, err := os.ReadFile(filepath.Join(root, svg))
	if err != nil {
		t.Fatal(err)
	}
	if xml.Unmarshal(body, new(struct{})) != nil || strings.Contains(string(body), "<script") || strings.Contains(string(body), "onload") || strings.Contains(string(body), "fixture.test") || !strings.Contains(string(body), "stroke-width") {
		t.Fatalf("wrong sanitized SVG: %s", body)
	}
	edited := tool.CallDetailed(t.Context(), chat, map[string]any{"description": "Change the drawing", "pictures": []any{svg}, "svg": `<svg><rect width="24" height="24"/></svg>`, "size": "96x64"})
	if edited.Err != nil || edited.Metadata["files"].([]any)[0].(map[string]any)["path"] == svg {
		t.Fatalf("editing overwrote the source: %+v", edited)
	}
}

func TestRasterImageEdits39k(t *testing.T) {
	original := image.NewNRGBA(image.Rect(0, 0, 36, 24))
	draw.Draw(original, original.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	for _, test := range []struct {
		edit pictureEdit
		w, h int
	}{
		{pictureEdit{Operation: "crop", X: 3, Y: 4, Width: 12, Height: 11}, 12, 11},
		{pictureEdit{Operation: "resize", Width: 18, Height: 12}, 18, 12},
		{pictureEdit{Operation: "rotate", Degrees: 90}, 24, 36},
		{pictureEdit{Operation: "box", X: 1, Y: 2, Width: 22, Height: 19}, 36, 24},
		{pictureEdit{Operation: "arrow", X: 1, Y: 2, X2: 22, Y2: 20}, 36, 24},
		{pictureEdit{Operation: "label", X: 1, Y: 2, Text: "Title"}, 36, 24},
		{pictureEdit{Operation: "blur", X: 1, Y: 2, Width: 22, Height: 19}, 36, 24},
		{pictureEdit{Operation: "block", X: 1, Y: 2, Width: 22, Height: 19}, 36, 24},
		{pictureEdit{Operation: "side_by_side"}, 72, 24},
	} {
		t.Run(test.edit.Operation, func(t *testing.T) {
			inputs := []image.Image{original}
			if test.edit.Operation == "side_by_side" {
				inputs = append(inputs, original)
			}
			result, err := editPictures(t.Context(), inputs, []pictureEdit{test.edit})
			if err != nil {
				t.Fatal(err)
			}
			if result.Bounds().Dx() != test.w || result.Bounds().Dy() != test.h {
				t.Fatal(result.Bounds())
			}
			if original.NRGBAAt(1, 2) != (color.NRGBA{R: 255, G: 255, B: 255, A: 255}) {
				t.Fatal("changed the source")
			}
			if test.edit.Operation == "box" || test.edit.Operation == "arrow" || test.edit.Operation == "block" {
				if result.NRGBAAt(1, 2) == original.NRGBAAt(1, 2) {
					t.Fatal("annotation missing")
				}
			}
		})
	}
}

func TestImageReadinessAndFallbackRespectFailureBoundaries37e(t *testing.T) {
	scene := `<svg viewBox="0 0 96 64"><circle cx="24" cy="24" r="10"/></svg>`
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
			tool.SetRasterizer(fixtureRaster)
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
			out := tool.CallDetailed(t.Context(), chat, map[string]any{"description": "Cloudy sky", "svg": scene})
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
			if out := tool.CallDetailed(stopped, chat, map[string]any{"description": "Cloudy sky", "svg": scene}); out.Err == nil {
				t.Fatal("fallback ran after Stop")
			}
		})
	}
}
