package chatstore

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

func TestNewChatFolderNames33f(t *testing.T) {
	store := New(t.TempDir())
	for _, tc := range []struct{ label, name string }{
		{"chat", "chat"}, {"chat", "chat-2"},
		{"can you write a sample report", "can-you-write-a-sample-report"},
		{"v1.2 sample smoke", "v1-2-sample-smoke"}, {"a/b:c", "a-b-c"},
		{"   ", "chat-3"}, {strings.Repeat("x", 300), strings.Repeat("x", 255)},
		{"CON", "_CON"}, {"Chat", "Chat-4"}, {" --会議__42 🚀-- ", "会議__42"},
	} {
		path, err := store.Create(tc.name, tc.label, time.Now())
		if err != nil || filepath.Base(path) != tc.name {
			t.Errorf("create %q = %q, %v; want %q", tc.label, filepath.Base(path), err, tc.name)
			continue
		}
		metadata, err := ReadMetadata(path)
		if err != nil || metadata.Label != tc.label {
			t.Errorf("stored label = %q, %v; want %q", metadata.Label, err, tc.label)
		}
	}
	renamed, err := store.Rename("chat-2", "renamed fixture / chat")
	if err != nil || filepath.Base(renamed) != "renamed-fixture-chat" {
		t.Fatalf("rename = %q, %v", renamed, err)
	}
}

func TestSanitizeNameWindowsTable(t *testing.T) {
	tests := []struct{ input, want string }{
		{"CON", "_CON"}, {"con.txt", "_con.txt"}, {"PRN", "_PRN"}, {"AUX.log", "_AUX.log"}, {"NUL", "_NUL"},
		{"COM1", "_COM1"}, {"com9.txt", "_com9.txt"}, {"LPT1", "_LPT1"}, {"lpt9.md", "_lpt9.md"},
		{`bad<>:"/\|?*name`, "bad_________name"}, {"control\x00\x1fname", "control__name"},
		{"", "chat"}, {".", "chat"}, {"..", "chat"}, {"trailing. .  ", "trailing"},
		{strings.Repeat("a", 200), strings.Repeat("a", 200)}, {"会議 🚀", "会議 🚀"},
	}
	for _, test := range tests {
		t.Run(test.input, func(t *testing.T) {
			if got := SanitizeName(test.input); got != test.want {
				t.Fatalf("SanitizeName(%q) = %q, want %q", test.input, got, test.want)
			}
		})
	}
	long := SanitizeName(strings.Repeat("🚀", 200))
	if units := len(utf16.Encode([]rune(long))); units > 255 {
		t.Fatalf("long name has %d UTF-16 units: %q", units, long)
	}
}

func TestAvailableNameUsesCaseInsensitiveDeterministicCounters(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"Same", "same (2)"} {
		if err := os.Mkdir(filepath.Join(root, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := AvailableName(root, "same"); err != nil || got != "same (3)" {
		t.Fatalf("AvailableName same = %q, %v", got, err)
	}
	if got, err := AvailableName(root, "CON"); err != nil || got != "_CON" {
		t.Fatalf("AvailableName CON = %q, %v", got, err)
	}
	long, err := AvailableName(root, strings.Repeat("x", 255))
	if err != nil {
		t.Fatal(err)
	}
	if units := len(utf16.Encode([]rune(long))); units > 255 {
		t.Fatalf("counter candidate has %d UTF-16 units", units)
	}
}
