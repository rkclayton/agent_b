package skills

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// CaptureKind is an opt-in document schema. Its source and destination are
// read from the same skill folder; a model cannot choose a destination.
type CaptureKind struct {
	Name        string             `json:"name"`
	Fields      []CaptureField     `json:"-"`
	Main        string             `json:"-"`
	SameWhen    []string           `json:"-"`
	Sums        []CaptureSum       `json:"-"`
	Destination CaptureDestination `json:"destination"`
	NeedsImage  bool               `json:"needs_image,omitempty"`
	Instruction string             `json:"-"`
	Hash        string             `json:"-"`
}

type CaptureField struct {
	Name     string         `json:"name"`
	Type     string         `json:"type"`
	Source   string         `json:"source,omitempty"`
	Required bool           `json:"required,omitempty"`
	Repeated bool           `json:"repeated,omitempty"`
	Check    string         `json:"check,omitempty"`
	Fields   []CaptureField `json:"fields,omitempty"`
}

type CaptureSum struct {
	Result   string   `json:"result"`
	Add      []string `json:"add"`
	Subtract []string `json:"subtract,omitempty"`
}

type CaptureDestination struct {
	Kind     string             `json:"kind"`
	Folder   string             `json:"folder,omitempty"`
	Name     string             `json:"name,omitempty"`
	Service  string             `json:"service,omitempty"`
	Send     *CaptureAPIRequest `json:"send,omitempty"`
	Change   *CaptureAPIRequest `json:"change,omitempty"`
	TakeBack *CaptureAPIRequest `json:"take_back,omitempty"`
	Find     *CaptureAPIRequest `json:"find,omitempty"`
	AnswerID string             `json:"answer_id,omitempty"`
	AskFirst *bool              `json:"ask_first,omitempty"`
}

type CaptureAPIRequest struct {
	Method string            `json:"method"`
	Path   string            `json:"path"`
	Body   json.RawMessage   `json:"body,omitempty"`
	Photo  *CaptureAPIPhoto  `json:"photo,omitempty"`
	Query  map[string]string `json:"query,omitempty"`
}

type CaptureAPIPhoto struct {
	Kind  string `json:"kind"`
	Field string `json:"field"`
}

func (d CaptureDestination) HoldsForApproval() bool {
	if d.AskFirst != nil {
		return *d.AskFirst
	}
	return d.Kind == "api" && d.TakeBack == nil
}

var captureFieldName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)
var captureAPIFieldName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]{0,63}$`)

func captureKind(source, path string) (*CaptureKind, string) {
	lines := strings.SplitN(strings.ReplaceAll(source, "\r\n", "\n"), "\n---\n", 2)
	if len(lines) != 2 {
		return nil, ""
	}
	var name string
	for _, line := range strings.Split(lines[0], "\n") {
		key, value, ok := strings.Cut(line, ":")
		if ok && strings.TrimSpace(key) == "capture_type" {
			name = strings.Trim(strings.TrimSpace(value), `"'`)
			if !ValidCaptureFlowName(name) {
				return nil, "capture_type needs 1–48 letters, digits, spaces, hyphens or underscores"
			}
		}
	}
	if name == "" {
		return nil, ""
	}
	kind := &CaptureKind{Name: name, Instruction: strings.TrimSpace(lines[1])}
	if len(kind.Instruction) == 0 || len(kind.Instruction) > 4096 {
		return kind, "SKILL.md needs recognition and reading directions up to 4,096 bytes"
	}
	dir := filepath.Dir(path)
	var schema struct {
		Fields   []CaptureField `json:"fields"`
		Main     string         `json:"main"`
		SameWhen []string       `json:"same_when,omitempty"`
		Sums     []CaptureSum   `json:"sums,omitempty"`
	}
	fields, err := readCaptureKindJSON(filepath.Join(dir, "fields.json"), &schema)
	if err != nil || !validCaptureFields(schema.Fields, false) || len(schema.SameWhen) > 8 || len(schema.Sums) > 16 {
		return kind, "fields.json does not describe a valid capture schema"
	}
	kind.Fields, kind.Main, kind.SameWhen, kind.Sums = schema.Fields, schema.Main, schema.SameWhen, schema.Sums
	checkKeys := append([]string{kind.Main}, kind.SameWhen...)
	for _, key := range checkKeys {
		i := slices.IndexFunc(kind.Fields, func(f CaptureField) bool { return f.Name == key && f.Type != "rows" && !f.Repeated })
		if i < 0 {
			return kind, "fields.json names an unknown main or duplicate field"
		}
	}
	for _, sum := range kind.Sums {
		terms := append(append([]string{sum.Result}, sum.Add...), sum.Subtract...)
		if len(sum.Add) == 0 || len(terms) > 16 || strings.Contains(sum.Result, ".") {
			return kind, "fields.json has an invalid total rule"
		}
		for _, term := range terms {
			if !numericCaptureField(kind.Fields, term) {
				return kind, "a total rule names a field that is not a number"
			}
		}
	}
	for _, field := range kind.Fields {
		kind.NeedsImage = kind.NeedsImage || field.Source == "seen" || slices.ContainsFunc(field.Fields, func(col CaptureField) bool { return col.Source == "seen" })
	}
	destination, err := readCaptureKindJSON(filepath.Join(dir, "destination.json"), &kind.Destination)
	if os.IsNotExist(err) {
		kind.Destination = CaptureDestination{Kind: "folder", Name: name}
	} else if err != nil || !validCaptureDestination(kind.Destination) {
		return kind, "destination.json needs an absolute folder or a configured service and valid API requests"
	}
	if kind.Destination.Name == "" {
		kind.Destination.Name = name
		if kind.Destination.Kind == "api" {
			kind.Destination.Name = kind.Destination.Service
		}
	}
	hash := sha256.New()
	for _, part := range [][]byte{[]byte(source), fields, destination} {
		hash.Write(part)
		hash.Write([]byte{0})
	}
	kind.Hash = hex.EncodeToString(hash.Sum(nil))
	return kind, ""
}

func validCaptureDestination(d CaptureDestination) bool {
	if d.Name != "" && !ValidCaptureFlowName(d.Name) {
		return false
	}
	if d.Kind == "folder" {
		return filepath.IsAbs(d.Folder) && d.Service == "" && d.Send == nil && d.Change == nil && d.TakeBack == nil && d.Find == nil && d.AnswerID == ""
	}
	if d.Kind != "api" || d.Folder != "" || strings.TrimSpace(d.Service) == "" || !captureAPIFieldName.MatchString(d.AnswerID) || d.Send == nil {
		return false
	}
	return validCaptureAPIRequest(d.Send, false) && validCaptureAPIRequest(d.Change, false) &&
		validCaptureAPIRequest(d.TakeBack, false) && validCaptureAPIRequest(d.Find, true)
}

func validCaptureAPIRequest(r *CaptureAPIRequest, find bool) bool {
	if r == nil {
		return true
	}
	path, err := url.Parse(r.Path)
	if err != nil || r.Path == "" || path.IsAbs() || path.Host != "" || path.RawQuery != "" || path.Fragment != "" ||
		strings.ContainsAny(r.Path, `{}\`) || strings.HasPrefix(r.Path, "//") {
		return false
	}
	for _, segment := range strings.Split(path.Path, "/") {
		if segment == "." || segment == ".." {
			return false
		}
	}
	if find {
		if r.Method != "GET" || len(r.Body) != 0 || r.Photo != nil {
			return false
		}
		for _, value := range r.Query {
			if value == "${capture_id}" {
				return true
			}
		}
		return false
	}
	if r.Method != "POST" && r.Method != "PUT" && r.Method != "PATCH" && r.Method != "DELETE" {
		return false
	}
	if len(r.Body) > 0 && r.Body[0] != '{' {
		return false
	}
	return r.Photo == nil || (r.Photo.Kind == "multipart" || r.Photo.Kind == "base64") && captureAPIFieldName.MatchString(r.Photo.Field)
}

func readCaptureKindJSON(path string, out any) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, 32769))
	if err != nil || len(raw) > 32768 {
		return nil, errors.New("capture skill file is too large or unreadable")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(out); err != nil {
		return nil, err
	}
	if decoder.Decode(new(any)) != io.EOF {
		return nil, errors.New("capture skill file has more than one value")
	}
	return raw, nil
}

func validCaptureFields(fields []CaptureField, columns bool) bool {
	if len(fields) == 0 || len(fields) > 32 {
		return false
	}
	seen := map[string]bool{}
	for _, field := range fields {
		if !captureFieldName.MatchString(field.Name) || field.Name == "capture_id" || seen[field.Name] {
			return false
		}
		seen[field.Name] = true
		switch field.Type {
		case "rows":
			if columns || !field.Repeated || field.Source != "" || field.Check != "" || !validCaptureFields(field.Fields, true) {
				return false
			}
		case "text", "number", "date":
			if len(field.Fields) != 0 || field.Source != "seen" && field.Source != "printed" && field.Source != "barcode" ||
				field.Check != "" && (field.Check != "vin_check_digit" || field.Type != "text") {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func numericCaptureField(fields []CaptureField, path string) bool {
	name, column, nested := strings.Cut(path, ".")
	for _, field := range fields {
		if field.Name != name {
			continue
		}
		if nested && field.Type == "rows" {
			return numericCaptureField(field.Fields, column)
		}
		return !nested && field.Type == "number" && !field.Repeated
	}
	return false
}
