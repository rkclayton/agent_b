package capture

// Item 379: a reviewed capture batch, the rows a phone extracted with one template and a person
// checked, delivered to a PC destination. docs/capture-batch-v1.md is the contract; every value
// stays a string (or null) so leading zeros and exact decimals survive every adapter.

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	MaxBatchBytes     = 4 << 20
	MaxBatchColumns   = 64
	MaxBatchRows      = 5000
	MaxBatchDocuments = 64
	MaxBatchPages     = 500
	MaxBatchValue     = 2000
	MaxBatchLabel     = 80
)

var batchKey = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)
var batchNumber = regexp.MustCompile(`^-?[0-9]+(\.[0-9]+)?$`)
var batchDate = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}$`)

type BatchTemplate struct {
	ID      string `json:"id"`
	Version int    `json:"version"`
	Name    string `json:"name"`
	Digest  string `json:"digest"`
}

type BatchColumn struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Type  string `json:"type"`
}

type BatchDocument struct {
	ID    string `json:"id"`
	Pages int    `json:"pages"`
}

type BatchRow struct {
	ID       string             `json:"id"`
	Document string             `json:"document"`
	Page     int                `json:"page"`
	Values   map[string]*string `json:"values"`
}

type Batch struct {
	V         int             `json:"v"`
	ID        string          `json:"batch_id"`
	Revision  int             `json:"revision"`
	CreatedAt time.Time       `json:"created_at"`
	Template  BatchTemplate   `json:"template"`
	Columns   []BatchColumn   `json:"columns"`
	Documents []BatchDocument `json:"documents"`
	Rows      []BatchRow      `json:"rows"`
	// Digest is the canonical form's SHA-256: the identity of this revision's content.
	Digest string `json:"-"`
}

func batchText(s string, limit int) bool {
	return s != "" && len(s) <= limit && utf8.ValidString(s) && !strings.ContainsAny(s, "\x00\r\n")
}

// DecodeBatch validates one batch and computes its content digest from the canonical form.
func DecodeBatch(raw []byte) (Batch, error) {
	var b Batch
	if len(raw) > MaxBatchBytes || json.Unmarshal(raw, &b) != nil {
		return Batch{}, errors.New("invalid capture batch")
	}
	if b.V != 1 || !ValidID(b.ID) || b.Revision < 1 || b.CreatedAt.IsZero() {
		return Batch{}, errors.New("invalid capture batch identity")
	}
	t := b.Template
	if !ValidID(t.ID) || t.Version < 1 || !batchText(t.Name, MaxBatchLabel) || !validHex(t.Digest, 64) {
		return Batch{}, errors.New("invalid capture batch template")
	}
	if len(b.Columns) == 0 || len(b.Columns) > MaxBatchColumns || len(b.Documents) == 0 || len(b.Documents) > MaxBatchDocuments || len(b.Rows) > MaxBatchRows {
		return Batch{}, errors.New("capture batch size out of range")
	}
	columns := make(map[string]string, len(b.Columns))
	for _, c := range b.Columns {
		if !batchKey.MatchString(c.ID) || columns[c.ID] != "" || !batchText(c.Label, MaxBatchLabel) || (c.Type != "text" && c.Type != "number" && c.Type != "date") {
			return Batch{}, fmt.Errorf("invalid capture batch column %q", c.ID)
		}
		columns[c.ID] = c.Type
	}
	pages := make(map[string]int, len(b.Documents))
	for _, d := range b.Documents {
		if !batchKey.MatchString(d.ID) || pages[d.ID] != 0 || d.Pages < 1 || d.Pages > MaxBatchPages {
			return Batch{}, fmt.Errorf("invalid capture batch document %q", d.ID)
		}
		pages[d.ID] = d.Pages
	}
	rows := make(map[string]bool, len(b.Rows))
	for _, r := range b.Rows {
		if !batchKey.MatchString(r.ID) || rows[r.ID] || r.Page < 1 || r.Page > pages[r.Document] || len(r.Values) != len(columns) {
			return Batch{}, fmt.Errorf("invalid capture batch row %q", r.ID)
		}
		rows[r.ID] = true
		for id, value := range r.Values {
			kind, known := columns[id]
			if !known {
				return Batch{}, fmt.Errorf("capture batch row %q names an unknown column", r.ID)
			}
			if value == nil {
				continue
			}
			v := *value
			if len(v) > MaxBatchValue || !utf8.ValidString(v) || strings.ContainsRune(v, 0) || kind == "number" && !batchNumber.MatchString(v) || kind == "date" && !validBatchDate(v) {
				return Batch{}, fmt.Errorf("capture batch row %q column %q is not a %s", r.ID, id, kind)
			}
		}
	}
	canonical, err := CanonicalJSON(raw)
	if err != nil {
		return Batch{}, errors.New("invalid capture batch")
	}
	sum := sha256.Sum256(canonical)
	b.Digest = hex.EncodeToString(sum[:])
	return b, nil
}

func validBatchDate(v string) bool {
	if !batchDate.MatchString(v) {
		return false
	}
	_, err := time.Parse(time.DateOnly, v)
	return err == nil
}

// CanonicalJSON is the published canonical form: object keys sorted by code unit, no whitespace,
// numbers as written, strings with only the escapes JSON requires. A template's digest is the
// SHA-256 of its definition's canonical form; a batch's content identity is its own.
func CanonicalJSON(raw []byte) ([]byte, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	if decoder.More() {
		return nil, errors.New("trailing data")
	}
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(out.Bytes(), []byte("\n")), nil
}

// formulaSafe keeps a spreadsheet from executing a text cell: one that a spreadsheet would read
// as a formula gets a leading apostrophe. A valid number in a number column is a number.
func formulaSafe(value, kind string) string {
	if value == "" || kind == "number" && batchNumber.MatchString(value) {
		return value
	}
	switch value[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + value
	}
	return value
}

// CSV writes the reviewed rows in column order, then where each row came from.
func (b Batch) CSV() []byte {
	var out bytes.Buffer
	w := csv.NewWriter(&out)
	header := make([]string, 0, len(b.Columns)+3)
	for _, c := range b.Columns {
		header = append(header, formulaSafe(c.Label, "text"))
	}
	w.Write(append(header, "row", "document", "page"))
	for _, r := range b.Rows {
		line := make([]string, 0, len(header)+3)
		for _, c := range b.Columns {
			value := ""
			if v := r.Values[c.ID]; v != nil {
				value = formulaSafe(*v, c.Type)
			}
			line = append(line, value)
		}
		w.Write(append(line, r.ID, r.Document, fmt.Sprint(r.Page)))
	}
	w.Flush()
	return out.Bytes()
}

// JSON writes the batch itself, canonical, so the saved file is the reviewed record.
func (b Batch) JSON() ([]byte, error) {
	raw, err := json.Marshal(b)
	if err != nil {
		return nil, err
	}
	return CanonicalJSON(raw)
}
