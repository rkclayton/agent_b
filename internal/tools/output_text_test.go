package tools

import (
	"encoding/binary"
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

func TestOutputTextPreservesConsoleText(t *testing.T) {
	save := func(string) (string, error) { t.Fatal("text classified as binary"); return "", nil }
	text := "\x1b[31mRésumé 日本語 🌎\x1b[0m\r\n"
	if got := OutputText(text, save); got != text {
		t.Fatal(got)
	}
	for _, order := range []binary.AppendByteOrder{binary.LittleEndian, binary.BigEndian} {
		for _, marker := range []string{"\ufeff", ""} {
			if order == binary.BigEndian && marker == "" {
				continue
			}
			raw := []byte{}
			for _, u := range utf16.Encode([]rune(marker + text)) {
				raw = order.AppendUint16(raw, u)
			}
			if got := OutputText(string(raw), save); got != text {
				t.Fatalf("decoded %q", got)
			}
		}
	}
}
func TestOutputTextRetainsOriginal(t *testing.T) {
	for _, raw := range []string{"before\n" + strings.Repeat("\x02\xff", 400) + "\nafter", "before\x00after", "before\n" + strings.Repeat("\x00", 200000) + "\nafter"} {
		saved := ""
		save := func(data string) (string, error) { saved = data; return "saved.bin", nil }
		got := OutputText(raw, save)
		if saved != raw || !strings.HasPrefix(got, "before") || !strings.HasSuffix(got, "after") || !strings.Contains(got, "saved.bin") || strings.ContainsRune(got, 0) {
			t.Fatalf("mixed output %.120q", got)
		}
		b := newProcessWindow(len(raw))
		_, _ = b.Write([]byte(raw))
		if v := b.readProcess(0, false, false).chatText(WithOutputSaver(t.Context(), save)); v != got {
			t.Fatalf("process read %.120q", v)
		}
	}
	if got := OutputText("\x00", func(string) (string, error) { return "", errors.New("quota full") }); !strings.Contains(got, "save failed: quota full") {
		t.Fatal(got)
	}
}
func TestBinaryCommandAtCaptureLimit(t *testing.T) {
	start := time.Now()
	b := newLockedBuffer(t.Context())
	block := make([]byte, 32768)
	for i := 0; i < shellOutputStopBytes; i += len(block) {
		_, _ = b.Write(block)
	}
	got := b.chatOutput(WithOutputSaver(t.Context(), func(raw string) (string, error) {
		if len(raw) != shellOutputStopBytes || strings.Count(raw, "\x00") != len(raw) {
			t.Errorf("saved %d", len(raw))
		}
		return "saved.bin", nil
	}))
	if got != "[binary output: 16777216 bytes saved at saved.bin]" {
		t.Fatalf("%.120q", got)
	}
	t.Logf("%d bytes, capacity %d, %d visible bytes in %v", b.total, b.b.Cap(), len(got), time.Since(start))
}
