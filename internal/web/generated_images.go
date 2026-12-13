package web

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"os"

	xdraw "golang.org/x/image/draw"

	"harness/internal/appmessage"
	"harness/internal/events"
)

const (
	generatedPreviewDimension = 640
	generatedPreviewBytes     = 512 << 10
	generatedDecodeBytes      = 64 << 20
	generatedDecodePixels     = 20_000_000
)

func (s *Server) readGeneratedImage(device, id string, asked appmessage.GeneratedImageRequest) []byte {
	if decoded, err := hex.DecodeString(asked.OutputID); err != nil || len(decoded) != sha256.Size ||
		(asked.Variant != "original" && asked.Variant != "preview") ||
		(asked.Offset != nil && (*asked.Offset < 0 || asked.Variant == "preview")) {
		return s.appProblem(id, http.StatusBadRequest, "invalid generated image request")
	}
	missing := func() []byte { return s.appProblem(id, http.StatusNotFound, "generated image is unavailable") }
	if device == "" || s.registry == nil || s.projector == nil || s.writers == nil {
		return missing()
	}
	chat, found := s.registry.Get(asked.SessionID)
	if !found || chat.Origin == "phone" {
		return missing()
	}
	if asked.Offset != nil && *asked.Offset > 0 {
		transfer := &s.phoneDownload
		transfer.mu.Lock()
		defer transfer.mu.Unlock()
		key := transfer.key
		if transfer.file == nil || key.device != device || key.chat != asked.SessionID ||
			key.run != asked.RunID || key.outputID != asked.OutputID {
			return s.appProblem(id, http.StatusConflict, "restart file download")
		}
		return s.phoneChunkResponse(transfer, id, *asked.Offset)
	}
	record, workspace, found := s.generatedImageRecord(device, asked)
	if !found {
		return missing()
	}
	if record.Bytes > phoneTransferLimit {
		return s.appProblem(id, http.StatusRequestEntityTooLarge, "file_too_large")
	}
	file, info, ok := openWorkspaceFile(workspace, record.Name)
	if !ok {
		return missing()
	}
	defer file.Close()
	if !info.Mode().IsRegular() || info.Size() != record.Bytes {
		return missing()
	}
	if asked.Offset != nil {
		return s.startGeneratedImageTransfer(device, id, asked, record, file)
	}
	limit := int64(phoneFileLimit)
	if asked.Variant == "preview" {
		limit = generatedDecodeBytes
	}
	if record.Bytes > limit {
		return s.appProblem(id, http.StatusRequestEntityTooLarge, "file_too_large")
	}
	body, err := io.ReadAll(io.LimitReader(file, record.Bytes+1))
	if err != nil || int64(len(body)) != record.Bytes || fmt.Sprintf("%x", sha256.Sum256(body)) != record.SHA256 {
		return missing()
	}
	mime, digest := record.MIME, record.SHA256
	if asked.Variant == "preview" {
		body, mime = generatedImagePreview(body, record)
		if len(body) == 0 {
			return s.appProblem(id, http.StatusNotFound, "generated image preview is unavailable")
		}
		digest = fmt.Sprintf("%x", sha256.Sum256(body))
	}
	return s.appResponse(id, http.StatusOK, map[string]any{
		"name": record.Name, "mime": mime, "bytes": len(body), "sha256": digest,
		"content": base64.RawURLEncoding.EncodeToString(body),
	})
}

func (s *Server) generatedImageRecord(device string, asked appmessage.GeneratedImageRequest) (appmessage.GeneratedImage, string, bool) {
	snapshot, found := s.projector.CurrentChat(asked.SessionID, false)
	if !found || len(snapshot.Timeline) == 0 {
		snapshot, _, found = s.openProjectedChat(asked.SessionID)
	}
	if !found {
		return appmessage.GeneratedImage{}, "", false
	}
	for index := len(snapshot.Timeline) - 1; index >= 0; index-- {
		event := snapshot.Timeline[index]
		if event.Type != events.ImagesGenerated || event.RunID != asked.RunID {
			continue
		}
		var generated appmessage.GeneratedImages
		encoded, err := json.Marshal(event.Data)
		if err != nil || json.Unmarshal(encoded, &generated) != nil || generated.Capability != appmessage.GeneratedImageCapability {
			continue
		}
		for _, picture := range generated.Images {
			if picture.ID != asked.OutputID || !picture.Valid() || !phoneFileName(picture.Name) {
				continue
			}
			expected := appmessage.GeneratedImageID(device, asked.SessionID, asked.RunID, generated.CallID, picture)
			if subtle.ConstantTimeCompare([]byte(expected), []byte(picture.ID)) != 1 {
				return appmessage.GeneratedImage{}, "", false
			}
			tool, found := s.retainedToolResult(asked.SessionID, "tool:"+generated.CallID)
			if found && tool.Name == "image" && tool.RunID == asked.RunID && tool.ToolWorkspace != "" && tool.Result["ok"] == true {
				return picture, tool.ToolWorkspace, true
			}
			return appmessage.GeneratedImage{}, "", false
		}
	}
	return appmessage.GeneratedImage{}, "", false
}

func (s *Server) startGeneratedImageTransfer(device, id string, asked appmessage.GeneratedImageRequest, picture appmessage.GeneratedImage, file *os.File) []byte {
	transfer := &s.phoneDownload
	transfer.mu.Lock()
	defer transfer.mu.Unlock()
	key := phoneTransferKey{
		device: device, chat: asked.SessionID, run: asked.RunID, outputID: asked.OutputID,
		name: picture.Name, size: picture.Bytes, digest: picture.SHA256, mime: picture.MIME,
	}
	if transfer.file != nil && transfer.key != key && transfer.key.device != device {
		return s.appProblem(id, http.StatusConflict, "file transfer busy")
	}
	if transfer.file == nil || transfer.key != key {
		if err := transfer.begin(key); err != nil {
			return s.appProblem(id, http.StatusInternalServerError, "could not stage file")
		}
		hash := sha256.New()
		count, err := io.Copy(io.MultiWriter(transfer.file, hash), io.LimitReader(file, picture.Bytes+1))
		if err != nil || count != picture.Bytes || fmt.Sprintf("%x", hash.Sum(nil)) != picture.SHA256 {
			transfer.clear()
			return s.appProblem(id, http.StatusNotFound, "generated image is unavailable")
		}
	}
	return s.phoneChunkResponse(transfer, id, 0)
}

func generatedImagePreview(source []byte, picture appmessage.GeneratedImage) ([]byte, string) {
	if picture.MIME == "image/svg+xml" {
		const original = `width="960" height="640"`
		const bounded = `width="640" height="427"`
		if len(source) <= generatedPreviewBytes && bytes.Contains(source, []byte(original)) {
			return bytes.Replace(source, []byte(original), []byte(bounded), 1), picture.MIME
		}
		return nil, ""
	}
	if picture.Width > generatedDecodePixels/picture.Height {
		return nil, ""
	}
	raster, _, err := image.Decode(bytes.NewReader(source))
	if err != nil || raster.Bounds().Dx() != picture.Width || raster.Bounds().Dy() != picture.Height {
		return nil, ""
	}
	longest := max(picture.Width, picture.Height)
	for bound := min(longest, generatedPreviewDimension); bound > 0; bound /= 2 {
		width := max(1, picture.Width*bound/longest)
		height := max(1, picture.Height*bound/longest)
		sized := image.NewNRGBA(image.Rect(0, 0, width, height))
		xdraw.ApproxBiLinear.Scale(sized, sized.Bounds(), raster, raster.Bounds(), xdraw.Src, nil)
		var output bytes.Buffer
		if err := png.Encode(&output, sized); err != nil {
			return nil, ""
		}
		if output.Len() <= generatedPreviewBytes {
			return output.Bytes(), "image/png"
		}
	}
	return nil, ""
}
