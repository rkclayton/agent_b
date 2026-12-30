package capturing

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/textproto"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"harness/internal/capture"
	"harness/internal/skills"
	"harness/internal/tools"
)

const captureAPISpool = ".api-upload"

func buildCaptureAPIRequest(folder string, record capture.Record, draft *routeDraft, spec *skills.CaptureAPIRequest, approved bool) (tools.CaptureServiceRequest, func(), error) {
	return buildCaptureAPIRequestWithID(folder, record, draft, spec, approved, "", record.ID)
}

func buildCaptureAPIRequestWithID(folder string, record capture.Record, draft *routeDraft, spec *skills.CaptureAPIRequest, approved bool, destinationID, requestID string) (tools.CaptureServiceRequest, func(), error) {
	if spec == nil {
		return tools.CaptureServiceRequest{}, nil, errCaptureAPIBody
	}
	request := tools.CaptureServiceRequest{Service: draft.Destination.Service, Method: spec.Method, Path: spec.Path, Key: requestID, AnswerID: draft.Destination.AnswerID, Approved: approved, Query: url.Values{}}
	fields := captureAPIFields(record.ID, draft)
	if destinationID != "" {
		fields["destination_id"] = destinationID
	}
	for key, template := range spec.Query {
		value, err := fillCaptureAPI(template, fields)
		if err != nil {
			return request, nil, err
		}
		switch value := value.(type) {
		case string:
			request.Query.Set(key, value)
		case json.Number:
			request.Query.Set(key, value.String())
		default:
			return request, nil, errCaptureAPIBody
		}
	}
	fieldsBody := map[string]any{}
	if len(spec.Body) != 0 {
		dec := json.NewDecoder(bytes.NewReader(spec.Body))
		dec.UseNumber()
		if err := dec.Decode(&fieldsBody); err != nil || fieldsBody == nil {
			return request, nil, errCaptureAPIBody
		}
		if _, err := fillCaptureAPI(fieldsBody, fields); err != nil {
			return request, nil, err
		}
	}
	raw, err := json.Marshal(fieldsBody)
	if err != nil {
		return request, nil, err
	}
	if spec.Photo == nil {
		if len(spec.Body) != 0 {
			request.Body, request.Length, request.ContentType = bytes.NewReader(raw), int64(len(raw)), "application/json"
		}
		return request, func() {}, nil
	}
	if _, collision := fieldsBody[spec.Photo.Field]; collision || len(record.Images) == 0 {
		return request, nil, errCaptureAPIBody
	}
	temp, err := os.OpenFile(filepath.Join(folder, captureAPISpool), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return request, nil, err
	}
	closeBody := func() { _ = temp.Close(); _ = os.Remove(temp.Name()) }
	request.ContentType, err = writeCaptureAPIPages(temp, folder, spec.Photo, raw, record.Images)
	if err != nil {
		closeBody()
		return request, nil, err
	}
	stat, err := temp.Stat()
	if err == nil {
		_, err = temp.Seek(0, io.SeekStart)
	}
	if err != nil {
		closeBody()
		return request, nil, err
	}
	request.Body, request.Length = temp, stat.Size()
	return request, closeBody, nil
}

func writeCaptureAPIPages(output io.Writer, folder string, photo *skills.CaptureAPIPhoto, raw []byte, images []capture.Image) (string, error) {
	if photo.Kind == "multipart" {
		writer := multipart.NewWriter(output)
		if photo.Field == "json" {
			return "", errCaptureAPIBody
		}
		header := textproto.MIMEHeader{"Content-Disposition": {`form-data; name="json"`}, "Content-Type": {"application/json"}}
		part, err := writer.CreatePart(header)
		if err != nil {
			return "", err
		}
		if _, err := part.Write(raw); err != nil {
			return "", err
		}
		for _, image := range images {
			header.Set("Content-Disposition", mime.FormatMediaType("form-data", map[string]string{"name": photo.Field, "filename": image.Name}))
			media, _, _ := mime.ParseMediaType(image.MediaType)
			if media == "" {
				media = "application/octet-stream"
			}
			header.Set("Content-Type", media)
			part, err := writer.CreatePart(header)
			if err != nil {
				return "", err
			}
			if err = copyCaptureAPIPhoto(part, folder, image); err != nil {
				return "", err
			}
		}
		return writer.FormDataContentType(), writer.Close()
	}
	if photo.Kind != "base64" {
		return "", errCaptureAPIBody
	}
	key, _ := json.Marshal(photo.Field)
	prefix := string(raw[:len(raw)-1])
	if len(raw) > 2 {
		prefix += ","
	}
	prefix += string(key) + ":"
	if len(images) > 1 {
		prefix += "["
	}
	if _, err := io.WriteString(output, prefix); err != nil {
		return "", err
	}
	for index, image := range images {
		opening := `"`
		if index > 0 {
			opening = `,"`
		}
		if _, err := io.WriteString(output, opening); err != nil {
			return "", err
		}
		encoder := base64.NewEncoder(base64.StdEncoding, output)
		if err := errors.Join(copyCaptureAPIPhoto(encoder, folder, image), encoder.Close()); err != nil {
			return "", err
		}
		if _, err := io.WriteString(output, `"`); err != nil {
			return "", err
		}
	}
	ending := "}"
	if len(images) > 1 {
		ending = "]}"
	}
	_, err := io.WriteString(output, ending)
	return "application/json", err
}

func copyCaptureAPIPhoto(to io.Writer, folder string, image capture.Image) error {
	if !capture.ValidName(image.Name) {
		return errCaptureAPIBody
	}
	file, err := os.Open(filepath.Join(folder, "images", image.Name))
	if err != nil {
		return err
	}
	defer file.Close()
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(to, hash), io.LimitReader(file, image.Bytes+1))
	if err != nil {
		return err
	}
	if n != image.Bytes || hex.EncodeToString(hash.Sum(nil)) != image.SHA256 {
		return errCaptureAPIBody
	}
	return nil
}

func captureAPIFields(id string, draft *routeDraft) map[string]any {
	out := map[string]any{}
	for _, field := range draft.Schema {
		if !field.Repeated {
			if value, ok := draft.Fields.Values[field.Name]; ok && value != "" {
				out[field.Name] = captureAPIField(field.Type, value)
			}
			continue
		}
		rows := make([]any, 0, len(draft.Fields.Rows[field.Name]))
		for _, values := range draft.Fields.Rows[field.Name] {
			if field.Type != "rows" {
				rows = append(rows, captureAPIField(field.Type, values[field.Name]))
				continue
			}
			row := make(map[string]any, len(values))
			for _, col := range field.Fields {
				if value, ok := values[col.Name]; ok && value != "" {
					row[col.Name] = captureAPIField(col.Type, value)
				}
			}
			rows = append(rows, row)
		}
		out[field.Name] = rows
	}
	out["capture_id"] = id
	return out
}

func captureAPIField(kind, value string) any {
	if kind != "number" {
		return value
	}
	neg := strings.HasPrefix(value, "-")
	whole, fraction, hasFraction := strings.Cut(strings.TrimPrefix(value, "-"), ".")
	whole = strings.TrimLeft(whole, "0")
	if whole == "" {
		whole = "0"
	}
	if hasFraction {
		whole += "." + fraction
	}
	if neg {
		whole = "-" + whole
	}
	return json.Number(whole)
}

func fillCaptureAPI(value any, fields map[string]any) (any, error) {
	switch value := value.(type) {
	case string:
		if key, ok := strings.CutPrefix(value, "${"); ok && strings.HasSuffix(key, "}") {
			filled, exists := fields[strings.TrimSuffix(key, "}")]
			if !exists {
				return nil, errCaptureAPIBody
			}
			return filled, nil
		}
	case map[string]any:
		for key, item := range value {
			filled, err := fillCaptureAPI(item, fields)
			if err != nil {
				return nil, err
			}
			value[key] = filled
		}
	case []any:
		for i, item := range value {
			filled, err := fillCaptureAPI(item, fields)
			if err != nil {
				return nil, err
			}
			value[i] = filled
		}
	}
	return value, nil
}
