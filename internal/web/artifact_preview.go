package web

import (
	"archive/zip"
	"encoding/base64"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"harness/internal/attachment"
	"harness/internal/ocr"
)

const (
	artifactFileLimit  = 32 << 20
	artifactLastColumn = 16383
)

var artifactPreviewSlots = make(chan struct{}, 3)

func serveArtifactPreview(w http.ResponseWriter, r *http.Request, file *os.File, info os.FileInfo) {
	query := r.URL.Query()
	limit, columns := 6, 24
	if query.Get("expanded") == "1" {
		limit, columns = 80, 80
	}
	offset, _ := strconv.Atoi(query.Get("offset"))
	sheet, _ := strconv.Atoi(query.Get("sheet"))
	page, _ := strconv.Atoi(query.Get("page"))
	column, _ := strconv.Atoi(query.Get("column"))
	if offset < 0 || offset > 1048575 || sheet < 0 || page < 0 || column < 0 || column > artifactLastColumn {
		writeError(w, http.StatusBadRequest, "Preview position is outside the artifact", "preview")
		return
	}
	select {
	case artifactPreviewSlots <- struct{}{}:
		defer func() { <-artifactPreviewSlots }()
	case <-r.Context().Done():
		return
	}
	var body any
	var err error
	switch strings.ToLower(filepath.Ext(info.Name())) {
	case ".csv", ".tsv":
		if info.Size() > artifactFileLimit {
			break
		}
		separator := ','
		if strings.EqualFold(filepath.Ext(info.Name()), ".tsv") {
			separator = '\t'
		}
		body, err = csvPreview(r, file, separator, offset, limit, column, columns)
	case ".xlsx":
		if info.Size() > artifactFileLimit {
			break
		}
		var archive *zip.Reader
		archive, err = zip.NewReader(file, info.Size())
		if err == nil {
			var table attachment.WorkbookPage
			table, err = attachment.PreviewWorkbook(archive, sheet, offset, limit, column, columns, 16<<20)
			body = struct {
				Kind string `json:"kind"`
				attachment.WorkbookPage
			}{"sheet", table}
		}
	case ".json":
		if info.Size() > 4<<20 {
			break
		}
		if query.Get("expanded") != "1" && info.Size() > 256<<10 {
			body = map[string]any{"kind": "json-summary"}
			break
		}
		var data []byte
		data, err = io.ReadAll(io.LimitReader(file, (4<<20)+1))
		if err == nil && len(data) <= 4<<20 && json.Valid(data) {
			body = map[string]any{"kind": "json", "value": json.RawMessage(data)}
		}
	case ".pdf":
		if info.Size() > artifactFileLimit {
			break
		}
		maxPixels := 384
		if query.Get("expanded") == "1" {
			maxPixels = 1100
		}
		body, err = pdfPreview(file, max(1, page), maxPixels)
	}
	if err != nil || body == nil {
		writeError(w, http.StatusUnprocessableEntity, "Preview unavailable", "preview")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, body)
}

func csvPreview(request *http.Request, file io.Reader, separator rune, offset, limit, column, columns int) (any, error) {
	reader := csv.NewReader(io.LimitReader(file, artifactFileLimit))
	reader.Comma = separator
	reader.FieldsPerRecord = -1
	reader.ReuseRecord = true
	headings, err := reader.Read()
	if err != nil {
		return nil, err
	}
	truncated := false
	nextColumn := 0
	bound := func(cells []string) []string {
		if len(cells) > column+columns {
			if column+columns <= artifactLastColumn {
				nextColumn = column + columns
			} else {
				truncated = true
			}
		}
		result := append([]string(nil), cells[min(column, len(cells)):min(len(cells), column+columns)]...)
		for column, text := range result {
			if len(text) > 256 {
				truncated = true
				result[column] = strings.ToValidUTF8(text[:256], "") + "…"
			}
		}
		return result
	}
	headers, rows := bound(headings), make([][]string, 0, limit)
	if column == 0 {
		headers[0] = strings.TrimPrefix(headers[0], "\uFEFF")
	}
	next := 0
	for index := 0; index <= offset+limit; index++ {
		if err := request.Context().Err(); err != nil {
			return nil, err
		}
		cells, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if index < offset {
			continue
		}
		if len(rows) == limit {
			next = offset + limit
			break
		}
		rows = append(rows, bound(cells))
	}
	return map[string]any{"kind": "sheet", "headers": headers, "rows": rows, "next": next, "next_column": nextColumn, "truncated": truncated}, nil
}

func pdfPreview(file io.Reader, page, maxPixels int) (any, error) {
	source, err := previewTempFile()
	if err != nil {
		return nil, err
	}
	defer os.Remove(source.Name())
	count, copyErr := io.Copy(source, io.LimitReader(file, artifactFileLimit+1))
	closeErr := source.Close()
	if err := errors.Join(copyErr, closeErr); err != nil {
		return nil, err
	}
	if count > artifactFileLimit {
		return nil, fmt.Errorf("PDF exceeds preview limit")
	}
	target, err := previewTempFile()
	if err != nil {
		return nil, err
	}
	defer os.Remove(target.Name())
	if err := target.Close(); err != nil {
		return nil, err
	}
	pages, err := ocr.RenderPDFPage(source.Name(), target.Name(), page, maxPixels)
	if err != nil {
		return nil, err
	}
	image, err := os.Open(target.Name())
	if err != nil {
		return nil, err
	}
	defer image.Close()
	data, err := io.ReadAll(io.LimitReader(image, (6<<20)+1))
	if err != nil || len(data) > 6<<20 || http.DetectContentType(data) != "image/png" {
		return nil, fmt.Errorf("PDF preview render was unavailable")
	}
	return map[string]any{"kind": "pdf", "page": page, "pages": pages, "image": base64.StdEncoding.EncodeToString(data)}, nil
}

func previewTempFile() (*os.File, error) {
	return os.CreateTemp("", "agentb-artifact-preview-*")
}
