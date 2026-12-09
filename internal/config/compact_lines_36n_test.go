package config

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Item 36n check 3: a settings file from the last release (no compaction lines of its own) is
// byte-identical after a start and a save, and its model reads the installation's 90 percent and
// the soft line's default.
func TestASettingsFileFromTheLastReleaseIsUnchanged36n(t *testing.T) {
	path := filepath.Join(t.TempDir(), "harness.json")
	cfg := Defaults(filepath.Dir(path))
	cfg.Connections[0].Model = "m"
	cfg.Connections[0].StoreActiveModel()
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	settled, _, _, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := settled.Save(path); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(path)
	if bytes.Contains(before, []byte("compact_at_pct")) || bytes.Contains(before, []byte("compact_when_done_pct")) {
		t.Fatal("a value was written for him")
	}
	loaded, _, _, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := loaded.Save(path); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.ReadFile(path); !bytes.Equal(before, after) {
		t.Fatal("a start and a save changed the file")
	}
	context := loaded.Connections[0].Context
	if hard := context.CompactLine(loaded.Context.SummaryPct); hard != .9 || context.SoftLine(hard) != DefaultCompactWhenDonePct {
		t.Fatalf("hard %v soft %v", hard, context.SoftLine(hard))
	}
}

// Item 36n check 4: 39 and 96 are refused, naming the range; 40 and 95 are kept; a soft line
// above the hard one is refused; blank (zero) is the installation's value or off.
func TestCompactionLinesOutsideTheRangeAreRefused36n(t *testing.T) {
	value := func(v float64) *float64 { return &v }
	for _, row := range []struct {
		name      string
		hard      float64
		soft      *float64
		wantField string
	}{
		{"compact at 39", .39, nil, "context.compact_at_pct: Compact at must be from 40 to 95 percent"},
		{"compact at 96", .96, nil, "context.compact_at_pct: Compact at must be from 40 to 95 percent"},
		{"run end 39", 0, value(.39), "context.compact_when_done_pct: Compact when a run ends must be from 40 to 95 percent, or blank for off"},
		{"run end 96", 0, value(.96), "context.compact_when_done_pct: Compact when a run ends must be from 40 to 95 percent, or blank for off"},
		{"run end above compact at", .7, value(.8), "context.compact_when_done_pct: Compact when a run ends cannot be above Compact at"},
		{"40 and 95", .95, value(.40), ""},
		{"blank", 0, value(0), ""},
	} {
		t.Run(row.name, func(t *testing.T) {
			cfg := Defaults(t.TempDir())
			cfg.Connections[0].Context.CompactAtPct, cfg.Connections[0].Context.CompactWhenDonePct = row.hard, row.soft
			err := cfg.Validate()
			if row.wantField == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.HasSuffix(err.Error(), row.wantField) {
				t.Fatalf("got %v, want …%s", err, row.wantField)
			}
		})
	}
}
