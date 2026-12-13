package agent

import (
	"slices"
	"testing"

	"harness/internal/delivery"
)

func TestOnlyExplicitFilesAreDelivered377(t *testing.T) {
	x := runState{produced: make(map[string]delivery.Source)}
	x.recordArtifact("notes.txt", 17, false, "")
	x.recordArtifact("scratch/nested.txt", 19, false, "")
	x.recordArtifact("report final.csv", 23, false, "")
	x.recordArtifact("script-output.txt", 29, true, "")
	x.recordArtifact("script-output.txt", 31, false, "")
	x.recordArtifact("draft.txt", 37, false, "")
	answer := "[Download report](report%20final.csv)\n`[Example](notes.txt)`\n~~~\n[Example](draft.txt)\n~~~\n[Outside](../scratch/nested.txt)"
	var names []string
	for _, source := range deliveryCandidates(x.produced, answer) {
		names = append(names, source.Path)
	}
	if want := []string{"report final.csv", "script-output.txt"}; !slices.Equal(names, want) {
		t.Fatalf("explicit files = %v; want %v", names, want)
	}
}
