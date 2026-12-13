package web

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"harness/internal/config"
)

func TestSkillIndexInspectionCacheAtItsBound37u(t *testing.T) {
	server := measuredServer(t, 0, 0)
	root := server.profileRoot()
	settings := make(map[string]config.SkillSetting)
	for index := range 20 {
		name := fmt.Sprintf("fixture-skill-%d", index)
		folder := filepath.Join(root, "skills", name)
		if err := os.MkdirAll(folder, 0o700); err != nil {
			t.Fatal(err)
		}
		text := fmt.Sprintf("---\nname: %s\ndescription: Reads local fixture measurements, checks input coverage and reports exact figures.\n---\nFixture instructions.\n", name)
		if err := os.WriteFile(filepath.Join(folder, "SKILL.md"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		settings[name] = config.SkillSetting{Enabled: true}
	}
	server.mu.Lock()
	server.cfg.Skills = settings
	server.mu.Unlock()

	started := time.Now()
	total := 0
	for index := 0; index <= len(server.skillIndexes); index++ {
		agentID := fmt.Sprintf("fixture-agent-%d", index)
		block := server.Index(agentID)
		if block == "" || !strings.Contains(block, "fixture-skill-19") || server.CachedSkillIndex(agentID) != block {
			t.Fatalf("skill index %d was incomplete or unstable", index)
		}
		if index > 0 {
			total += len(block)
		}
	}
	if server.CachedSkillIndex("fixture-agent-0") != "" {
		t.Fatal("the oldest catalog was retained after rotation")
	}

	last := fmt.Sprintf("fixture-agent-%d", len(server.skillIndexes))
	server.mu.Lock()
	server.cfg.Skills["fixture-skill-19"] = config.SkillSetting{Enabled: false}
	server.mu.Unlock()
	if server.CachedSkillIndex(last) != "" {
		t.Fatal("a previous skill index survived a toggle change")
	}
	t.Logf("%d cached indexes held %d text bytes for 20 enabled skills; fixture populated and rotated in %s", len(server.skillIndexes), total, time.Since(started))
}
