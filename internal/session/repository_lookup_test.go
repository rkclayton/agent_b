package session

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestRepositoryLookupVerifiesOnlyRelevantLocalCandidates37s(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "acme")
	android := filepath.Join(root, "acme-android")
	mac := filepath.Join(root, "acme-mac")
	share := filepath.Join(root, "offline-share")
	profile := filepath.Join(root, "profile")
	managed := filepath.Join(profile, "chats", "one")
	for _, checkout := range []string{source, android, mac, profile} {
		gitDir := filepath.Join(checkout, ".git")
		if err := os.MkdirAll(gitDir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(gitDir, "HEAD"), []byte("ref: refs/heads/main\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(managed, 0700); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(root, "stale")
	entries := []Repository{
		{Path: share, Aliases: []string{"acme", "shared alias"}},
		{Path: android, Aliases: []string{"sibling fixture"}},
		{Path: mac, Aliases: []string{"sibling fixture"}},
		{Path: stale, Aliases: []string{"old reference"}},
		{Path: profile, Aliases: []string{"install profile"}},
		{Path: source, Aliases: []string{"source fixture"}},
	}
	local := func(path string) bool { return path != share }
	for _, check := range []struct {
		name, workspace, query, status string
		targets, verified              []string
		entries                        []Repository
	}{
		{"source", managed, "acme", "found", []string{source}, []string{source}, entries},
		{"implicit windows name", managed, "acme Windows", "found", []string{source}, []string{source}, entries},
		{"android", managed, "ACME Android", "found", []string{android}, []string{android}, entries},
		{"mac", managed, "acme_mac", "found", []string{mac}, []string{mac}, entries},
		{"ambiguous aliases", managed, "sibling fixture", "ambiguous", []string{android, mac}, []string{android, mac}, entries},
		{"offline alias", managed, "shared alias", "none", nil, nil, entries},
		{"stale metadata", managed, "old reference", "none", nil, []string{stale}, entries},
		{"profile data", managed, "install profile", "none", nil, nil, entries},
		{"selected checkout without metadata", source, "acme", "found", []string{source}, []string{source}, nil},
		{"empty metadata", managed, "acme", "none", nil, nil, nil},
		{"selected network", share, "offline share", "selected_network", []string{share}, nil, entries},
	} {
		t.Run(check.name, func(t *testing.T) {
			var checked, paths []string
			got := lookupRepository(t.Context(), check.workspace, profile, check.query, check.entries, local, func(path string) bool {
				checked = append(checked, path)
				return verifyCheckout(path)
			})
			for _, candidate := range got.Candidates {
				paths = append(paths, candidate.Path)
			}
			if got.Status != check.status || !reflect.DeepEqual(paths, check.targets) || !reflect.DeepEqual(checked, check.verified) {
				t.Fatalf("status=%s paths=%q checked=%q", got.Status, paths, checked)
			}
		})
	}
}

func TestRepositoryLookupBoundsChecksAtRegistryCapacity37s(t *testing.T) {
	root := t.TempDir()
	entries := make([]Repository, repositoryLimit)
	for i := range entries {
		entries[i] = Repository{Path: filepath.Join(root, fmt.Sprintf("checkout-%03d", i)), Aliases: []string{"acme"}}
	}
	checks := 0
	result := lookupRepository(t.Context(), "", "", "acme", entries, func(string) bool { return true }, func(string) bool {
		checks++
		return true
	})
	if result.Status != "ambiguous" || len(result.Candidates) != lookupCandidateLimit || checks != lookupCandidateLimit {
		t.Fatalf("status=%s candidates=%d checks=%d", result.Status, len(result.Candidates), checks)
	}
	t.Logf("entries=%d candidates=%d verification checks=%d", len(entries), len(result.Candidates), checks)
}
