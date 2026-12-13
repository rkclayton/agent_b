package agent

import (
	"context"

	"harness/internal/appmessage"
	"harness/internal/events"
)

type phoneOutputKey struct{}

// WithPhoneOutput carries the authenticated pairing while the request is queued
// and throughout its eventual run. It is never a model or journal field.
func WithPhoneOutput(ctx context.Context, pairing string) context.Context {
	return context.WithValue(ctx, phoneOutputKey{}, pairing)
}

func (x *runState) publishGeneratedImages(item *runToolResult) {
	if !item.ok || item.call.Name != "image" || x.s.Origin == "phone" || x.ctx.Err() != nil {
		return
	}
	pairing, _ := x.ctx.Value(phoneOutputKey{}).(string)
	if pairing == "" {
		return
	}
	files, _ := item.metadata["files"].([]any)
	output := appmessage.GeneratedImages{Capability: appmessage.GeneratedImageCapability, Turn: x.turn, CallID: item.call.ID}
	for _, value := range files[:min(len(files), 8)] {
		file, _ := value.(map[string]any)
		name, _ := file["path"].(string)
		mime, _ := file["mime"].(string)
		width, _ := file["width"].(int)
		height, _ := file["height"].(int)
		bytes, _ := file["bytes"].(int64)
		digest, _ := file["sha256"].(string)
		image := appmessage.GeneratedImage{Name: name, MIME: mime, Width: width, Height: height, Bytes: bytes, SHA256: digest}
		if !image.Valid() {
			continue
		}
		image.ID = appmessage.GeneratedImageID(pairing, x.s.ID, x.runID, item.call.ID, image)
		output.Images = append(output.Images, image)
	}
	if len(output.Images) > 0 {
		x.r.bus.Publish(events.New(events.ImagesGenerated, x.s.ID, x.runID, output))
	}
}
