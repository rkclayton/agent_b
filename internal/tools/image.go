package tools

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "golang.org/x/image/webp"

	"harness/internal/attachment"
	"harness/internal/config"
	"harness/internal/llm"
	"harness/internal/session"
)

type Image struct {
	mu       sync.RWMutex
	cfg      config.Config
	snapshot func() config.Config
	record   ImageCalibration
	health   *ImageHealth
}

func NewImage() *Image      { return &Image{} }
func (*Image) Name() string { return "image" }
func (*Image) Description() string {
	return "Make or change pictures through the effective provider, or create an editable offline illustration using a scene in Automatic. Files are saved in the chat folder."
}
func (*Image) Schema() map[string]any {
	return map[string]any{"type": "object", "properties": map[string]any{
		"description": map[string]any{"description": "Describe the image to generate or the changes to make.", "type": "string"},
		"pictures":    map[string]any{"description": "Image file paths to edit; omit to generate from text.", "type": "array", "items": map[string]any{"type": "string"}, "maxItems": 16},
		"size":        map[string]any{"description": "Requested pixel dimensions for the image server, e.g. 1024x1024; omit for its default.", "type": "string"},
		"count":       map[string]any{"description": "Number of images to make (1–4); defaults to one.", "type": "integer", "minimum": 1, "maximum": 4, "default": 1},
		"scene":       illustrationSchema(),
	}, "required": []string{"description"}}
}

func ImageEffect(decision config.ImageDecision, args map[string]any) string {
	if args["reference_only"] == true {
		return "Reads the offered tool definition without executing it."
	}
	pictures, _ := args["pictures"].([]any)
	if decision.Illustration && (!decision.HasProvider || isIllustrationEdit(pictures)) {
		return "Renders an SVG illustration locally and saves the output."
	}
	if decision.HasProvider {
		return "Sends the prompt and any edit images to the selected provider and saves its output."
	}
	return "The selected image provider is currently unavailable."
}

func ImageSchemaFor(decision config.ImageDecision, schema map[string]any) {
	properties, _ := schema["properties"].(map[string]any)
	field := func(name, description string) {
		if spec, ok := properties[name].(map[string]any); ok {
			spec["description"] = description
		}
	}
	if decision.Illustration && !decision.HasProvider {
		field("count", "One offline scene per call.")
		if count, ok := properties["count"].(map[string]any); ok {
			count["maximum"] = 1
		}
		field("pictures", "A single SVG illustration previously created by this tool can be edited.")
		field("size", "Provider dimensions. An offline illustration uses the dimensions in its scene.")
	} else if decision.HasProvider {
		field("count", "One to four images per provider call, eight per run. Offline illustrations use one.")
		if !decision.Provider.Edit {
			field("pictures", "The selected workflow generates from text. A workflow with an image input supports edits.")
		}
	}
}
func (i *Image) Configure(cfg config.Config) { i.mu.Lock(); i.cfg = cfg; i.mu.Unlock() }

// DescriptionFor offers changing pictures only when the backend can (item 345:
// a ComfyUI workflow without an image input makes pictures only).
func (i *Image) DescriptionFor(map[string]bool) string {
	cfg := i.config()
	if strings.EqualFold(strings.TrimSpace(cfg.Images.Provider), "comfyui") && cfg.Images.ComfyUI.ImageNode == "" {
		return "Make pictures from a description. Returned pictures are saved in the chat folder."
	}
	return i.Description()
}
func (i *Image) SetTiming(snapshot func() config.Config, record ImageCalibration) {
	i.snapshot, i.record = snapshot, record
}

func (i *Image) SetHealth(health *ImageHealth) { i.health = health }

func (i *Image) config() config.Config {
	if i.snapshot != nil {
		return i.snapshot()
	}
	i.mu.RLock()
	defer i.mu.RUnlock()
	return i.cfg
}

func (i *Image) Call(ctx context.Context, item *session.Session, args map[string]any) (string, error) {
	var result imageRun
	return i.call(ctx, item, args, &result)
}

type imageRun struct {
	timing, providerReason, illustrationPath string
	files                                    []any
}

func (i *Image) call(ctx context.Context, item *session.Session, args map[string]any, result *imageRun) (string, error) {
	description, _ := args["description"].(string)
	description = strings.TrimSpace(description)
	if description == "" {
		return "", fmt.Errorf("description is required")
	}
	count := 1
	if value, ok := args["count"].(float64); ok {
		count = int(value)
	}
	if count < 1 || count > 4 {
		return "", fmt.Errorf("count must be from one to four")
	}
	cfg := i.config()
	agent, connection, _, _ := item.ImageScope()
	enabled := cfg.AgentImageEnabled(agent, true)
	if item.Role != "" && item.Role != "b" {
		enabled = item.ToolEnabled("image")
	}
	decision := config.DecideImage(cfg, enabled, connection)
	if !decision.Enabled {
		return "", errors.New("image is off for this agent")
	}
	pictures, validPictures := args["pictures"].([]any)
	if args["pictures"] != nil && !validPictures {
		return "", errors.New("pictures must be a list of files")
	}
	if decision.Illustration && (!decision.HasProvider || isIllustrationEdit(pictures)) {
		return i.illustrate(ctx, item, args, count, pictures, result)
	}
	if !decision.HasProvider {
		return "", errors.New("the selected image provider is unavailable; review Agents → Skills & Tools → Image or switch to Automatic")
	}
	backend := decision.Provider
	input, err := imageInputs(ctx, item, args["pictures"])
	if err != nil {
		return "", err
	}
	if len(input) > 0 && !backend.Edit {
		return "", fmt.Errorf("the configured ComfyUI workflow has no image input, so it cannot change a picture")
	}
	if !item.ReserveGeneratedImages(count) {
		return "", fmt.Errorf("picture limit is eight per run")
	}
	results, err := GeneratePictures(ctx, cfg, backend, llm.ImageRequest{
		Prompt: description, Size: strings.TrimSpace(stringArg(args, "size")), Count: count, Images: input,
	}, i.config, i.record, i.health, &result.timing)
	if err != nil {
		item.ReleaseGeneratedImages(count)
		var failure imageProviderFailure
		if errors.As(err, &failure) {
			result.providerReason = failure.reason
			if ctx.Err() == nil && decision.Illustration && failure.fallback && len(input) == 0 {
				content, illustrationErr := i.illustrate(ctx, item, args, count, nil, result)
				if illustrationErr == nil {
					return content, nil
				}
				return "", fmt.Errorf("%w · offline illustration: %v", err, illustrationErr)
			}
		}
		return "", err
	}
	if len(results) > count {
		if backend.Kind != "comfyui" || !item.ReserveGeneratedImages(len(results)-count) {
			item.ReleaseGeneratedImages(count)
			return "", fmt.Errorf("server returned more pictures than the run can accept")
		}
	}
	if len(results) < count {
		item.ReleaseGeneratedImages(count - len(results))
	}
	paths := make([]string, 0, len(results))
	for index, picture := range results {
		ext, valid := imageExtension(picture.Data, picture.Format)
		if !valid {
			return "", fmt.Errorf("server returned a file that is not a picture")
		}
		name := fmt.Sprintf("image-%d-%d.%s", time.Now().UTC().UnixNano(), index+1, ext)
		root, rootErr := item.WriteRoot(name)
		if rootErr != nil {
			return "", rootErr
		}
		path, resolveErr := Resolve(root, name)
		if resolveErr != nil {
			return "", resolveErr
		}
		if writeErr := os.WriteFile(path, picture.Data, 0o600); writeErr != nil {
			return "", writeErr
		}
		record := imageOutput(name, http.DetectContentType(picture.Data), picture.Data)
		if dimensions, _, err := image.DecodeConfig(bytes.NewReader(picture.Data)); err == nil {
			record["width"], record["height"] = dimensions.Width, dimensions.Height
		}
		result.files = append(result.files, record)
		paths = append(paths, filepath.ToSlash(name))
	}
	return "saved pictures: " + strings.Join(paths, ", "), nil
}

func isIllustrationEdit(pictures []any) bool {
	if len(pictures) != 1 {
		return false
	}
	name, _ := pictures[0].(string)
	return strings.HasPrefix(filepath.Base(name), "illustration-") && strings.EqualFold(filepath.Ext(name), ".svg")
}

func (i *Image) illustrate(ctx context.Context, item *session.Session, args map[string]any, count int, pictures []any, result *imageRun) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if count != 1 {
		return "", errors.New("offline illustration draws one scene per call")
	}
	var prior illustrationScene
	if len(pictures) != 0 {
		if !isIllustrationEdit(pictures) {
			return "", errors.New("offline editing supports an SVG illustration created by this tool")
		}
		source := pictures[0].(string)
		root, err := item.ReadRoot(source)
		if err != nil {
			return "", err
		}
		path, err := resolveForSessionTool(ctx, item, root, source)
		if err != nil {
			return "", err
		}
		prior, err = readIllustration(path)
		if err != nil {
			return "", err
		}
	}
	scene, err := parseIllustration(args["scene"], prior)
	if err != nil {
		return "", err
	}
	if !item.ReserveGeneratedImages(1) {
		return "", errors.New("picture limit is eight per run")
	}
	committed := false
	defer func() {
		if !committed {
			item.ReleaseGeneratedImages(1)
		}
	}()
	var id [6]byte
	if _, err := rand.Read(id[:]); err != nil {
		return "", err
	}
	name := fmt.Sprintf("illustration-%x.svg", id)
	root, err := item.WriteRoot(name)
	if err != nil {
		return "", err
	}
	path, err := Resolve(root, name)
	if err != nil {
		return "", err
	}
	body := renderIllustration(scene)
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := os.WriteFile(path, body, 0o600); err != nil {
		return "", err
	}
	committed = true
	result.illustrationPath = name
	record := imageOutput(name, "image/svg+xml", body)
	record["kind"], record["editable"] = "illustration", true
	record["width"], record["height"] = 960, 640
	result.files = append(result.files, record)
	return "saved pictures: " + name, nil
}

func imageOutput(name, mime string, data []byte) map[string]any {
	return map[string]any{
		"path": name, "mime": mime, "bytes": int64(len(data)), "sha256": fmt.Sprintf("%x", sha256.Sum256(data)),
		"location": "workspace", "explicit": true,
	}
}

func (i *Image) CallDetailed(ctx context.Context, item *session.Session, args map[string]any) CallDetail {
	var result imageRun
	content, err := i.call(ctx, item, args, &result)
	metadata := map[string]any{"image_timing": result.timing}
	if result.providerReason != "" {
		metadata["image_provider_reason"] = result.providerReason
	}
	if err != nil {
		return CallDetail{Err: err, Metadata: metadata}
	}
	metadata["files"] = result.files
	if result.illustrationPath != "" {
		content += "\nOffline illustration · editable SVG. PNG export is available in the desktop chat."
		if result.providerReason != "" {
			content += "\nProvider outcome: " + result.providerReason
		}
	}
	return CallDetail{Content: content, Metadata: metadata}
}

func imageInputs(ctx context.Context, item *session.Session, raw any) ([]llm.ImageInput, error) {
	values, ok := raw.([]any)
	if raw == nil {
		return nil, nil
	}
	if !ok {
		return nil, fmt.Errorf("pictures must be a list of files")
	}
	result := make([]llm.ImageInput, 0, len(values))
	for _, value := range values {
		name, ok := value.(string)
		if !ok || strings.TrimSpace(name) == "" {
			return nil, fmt.Errorf("each picture must name a file")
		}
		if attachment.Classify(name) != attachment.Image {
			return nil, fmt.Errorf("picture is not an image file: %s", name)
		}
		root, err := item.ReadRoot(name)
		if err != nil {
			return nil, err
		}
		path, err := resolveForSessionTool(ctx, item, root, name)
		if err != nil {
			return nil, err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		if len(data) > 20<<20 {
			return nil, fmt.Errorf("picture exceeds 20 MiB: %s", name)
		}
		result = append(result, llm.ImageInput{Name: filepath.Base(name), Data: data})
	}
	return result, nil
}

func imageCallError(err error) error {
	var shape *llm.ImageHTTPError
	if errors.As(err, &shape) {
		if shape.Status == http.StatusUnauthorized || shape.Status == http.StatusForbidden {
			return fmt.Errorf("the server refused the key")
		}
		if shape.Status == http.StatusNotFound || shape.Status == http.StatusMethodNotAllowed {
			return fmt.Errorf("the server does not serve pictures")
		}
		if shape.Status >= 400 && shape.Status < 500 {
			return fmt.Errorf("the server refused the description: %s", imageOneLine(shape.Message))
		}
	}
	var network net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &network) && network.Timeout()) {
		return fmt.Errorf("the picture request timed out")
	}
	return fmt.Errorf("picture request failed: %s", imageOneLine(err.Error()))
}

func imageExtension(data []byte, _ string) (string, bool) {
	kind := http.DetectContentType(data)
	switch kind {
	case "image/png":
		return "png", true
	case "image/jpeg":
		return "jpg", true
	case "image/gif":
		return "gif", true
	case "image/webp":
		return "webp", true
	}
	return "", false
}

func stringArg(args map[string]any, name string) string {
	value, _ := args[name].(string)
	return value
}
func imageOneLine(value string) string { return strings.Join(strings.Fields(value), " ") }
