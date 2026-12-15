package capture

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

type batchVectors struct {
	Canonical []struct{ Input, Canonical string } `json:"canonical_form"`
	Template  struct {
		Definition json.RawMessage `json:"definition"`
		Canonical  string          `json:"canonical"`
		Digest     string          `json:"digest"`
	} `json:"template_identity"`
	Batches []struct {
		Name   string          `json:"name"`
		Batch  json.RawMessage `json:"batch"`
		Digest string          `json:"digest"`
		CSV    string          `json:"csv"`
	} `json:"batches"`
	Invalid []struct {
		Reason string          `json:"reason"`
		Batch  json.RawMessage `json:"batch"`
	} `json:"invalid"`
}

func readBatchVectors(t *testing.T) batchVectors {
	t.Helper()
	raw, err := os.ReadFile("../../docs/capture-batch-v1-vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var v batchVectors
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestBatchVectorsDecodeDigestAndRender379(t *testing.T) {
	v := readBatchVectors(t)
	for _, c := range v.Canonical {
		got, err := CanonicalJSON([]byte(c.Input))
		if err != nil || string(got) != c.Canonical {
			t.Fatalf("canonical %q = %q %v, want %q", c.Input, got, err, c.Canonical)
		}
	}
	canonical, err := CanonicalJSON(v.Template.Definition)
	sum := sha256.Sum256(canonical)
	if err != nil || string(canonical) != v.Template.Canonical || hex.EncodeToString(sum[:]) != v.Template.Digest {
		t.Fatalf("template canonical %s digest %x", canonical, sum)
	}
	if len(v.Batches) != 2 {
		t.Fatalf("want two batch vectors, got %d", len(v.Batches))
	}
	for _, c := range v.Batches {
		b, err := DecodeBatch(c.Batch)
		if err != nil {
			t.Fatalf("%s: %v", c.Name, err)
		}
		if b.Digest != c.Digest || string(b.CSV()) != c.CSV || b.Template.Digest != v.Template.Digest {
			t.Fatalf("%s: digest %s csv %q", c.Name, b.Digest, b.CSV())
		}
		// the same content with other whitespace and key order is the same revision
		var loose map[string]any
		json.Unmarshal(c.Batch, &loose)
		again, _ := json.MarshalIndent(loose, "", "    ")
		if b2, err := DecodeBatch(again); err != nil || b2.Digest != b.Digest {
			t.Fatalf("%s: reformatted digest %s %v", c.Name, b2.Digest, err)
		}
		saved, err := b.JSON()
		if b3, err2 := DecodeBatch(saved); err != nil || err2 != nil || b3.Digest != b.Digest {
			t.Fatalf("%s: the saved JSON is not the same batch: %v %v", c.Name, err, err2)
		}
	}
	first, _ := DecodeBatch(v.Batches[0].Batch)
	if got := *first.Rows[0].Values["po"]; got != "00451" {
		t.Fatalf("leading zeros lost: %q", got)
	}
	if first.Rows[2].Values["received"] != nil || !strings.Contains(string(first.CSV()), "'=SUM(A1),-2.50,,") {
		t.Fatalf("null, formula guard or negative number wrong:\n%s", first.CSV())
	}
	for _, c := range v.Invalid {
		if _, err := DecodeBatch(c.Batch); err == nil {
			t.Fatalf("accepted: %s", c.Reason)
		}
	}
}

// A batch at its row bound, near its byte bound, decodes, digests and renders in one pass each.
func TestBatchAtItsBound379(t *testing.T) {
	columns := []map[string]string{}
	for i := range 12 {
		columns = append(columns, map[string]string{"id": fmt.Sprintf("c%d", i), "label": fmt.Sprintf("Column %d", i), "type": []string{"text", "number", "date"}[i%3]})
	}
	rows := []map[string]any{}
	for r := range MaxBatchRows {
		values := map[string]any{}
		for i := range 12 {
			values[fmt.Sprintf("c%d", i)] = []string{"=Northwind Supply 00451", "1234.50", "2026-12-15"}[i%3]
		}
		rows = append(rows, map[string]any{"id": fmt.Sprintf("r%d", r), "document": "d1", "page": 1 + r%500, "values": values})
	}
	batch := map[string]any{"v": 1, "batch_id": strings.Repeat("ab", 16), "revision": 1, "created_at": "2026-12-15T09:00:00Z",
		"template": map[string]any{"id": strings.Repeat("cd", 16), "version": 1, "name": "Bound", "digest": strings.Repeat("0", 64)},
		"columns": columns, "documents": []map[string]any{{"id": "d1", "pages": 500}}, "rows": rows}
	raw, _ := json.Marshal(batch)
	if len(raw) > MaxBatchBytes {
		t.Fatalf("fixture is %d bytes, over the bound", len(raw))
	}
	start := time.Now()
	decoded, err := DecodeBatch(raw)
	if err != nil {
		t.Fatal(err)
	}
	csv := decoded.CSV()
	if _, err := decoded.JSON(); err != nil {
		t.Fatal(err)
	}
	t.Logf("%d rows, %d bytes in, %d CSV bytes: decode, digest, CSV and JSON in %s", len(decoded.Rows), len(raw), len(csv), time.Since(start))
	if raw2, _ := json.Marshal(batch); len(raw2)+1 <= MaxBatchBytes {
		over := append(raw2[:len(raw2)-1], []byte(`,"pad":"`+strings.Repeat("x", MaxBatchBytes)+`"}`)...)
		if _, err := DecodeBatch(over); err == nil {
			t.Fatal("a batch over the byte bound was accepted")
		}
	}
}
