package config

import (
	"slices"
	"testing"
)

// Item 34a: a saved list that is still the previous default gains the new
// specialist sources; a list the person changed is kept as it is.
func TestSearchEngineListMigrates34a(t *testing.T) {
	if got := migrateSearchEngines(append([]string(nil), previousSearchEngines...)); !slices.Contains(got, "mdn") || !slices.Contains(got, "microsoft_learn") {
		t.Fatalf("previous default: %v", got)
	}
	custom := []string{"bing", "wikipedia"}
	if got := migrateSearchEngines(custom); !slices.Equal(got, custom) {
		t.Fatalf("customized: %v", got)
	}
	if !slices.Equal(migrateSearchEngines(Defaults("x").Tools.WebSearch.Engines), Defaults("x").Tools.WebSearch.Engines) {
		t.Fatal("the current default changed on load")
	}
}
