package config

import (
	"path/filepath"
	"testing"
)

func TestReadAloudSpeed836(t *testing.T) {
	root := t.TempDir()
	cfg := Defaults(root)
	file := filepath.Join(root, "harness.json")
	if cfg.Chat.ReadAloudSpeed != "" {
		t.Fatal("default speed")
	}
	for _, voice := range []string{"kokoro:af_bella", "Local"} {
		for _, speed := range []string{"0.75", "1", "1.25", "1.5", "1.75", "2"} {
			cfg.Chat.ReadAloudVoice = voice
			cfg.Chat.ReadAloudSpeed = speed
			if err := cfg.Save(file); err != nil {
				t.Fatal(err)
			}
			loaded, _, _, err := Load(file)
			if err != nil || loaded.Chat.ReadAloudSpeed != speed || loaded.Chat.ReadAloudVoice != voice {
				t.Fatalf("reload %q %q: %v", voice, speed, err)
			}
		}
	}
	cfg.Chat.ReadAloudSpeed = "3"
	if err := cfg.Validate(); err == nil {
		t.Fatal("unsupported speed")
	}
}
