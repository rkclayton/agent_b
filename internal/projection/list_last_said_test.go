package projection

import (
	"strings"
	"testing"
)

func TestLastSaidLineOmitsCodeAndPathsAndLimitsUnicode(t *testing.T) {
	for _, text := range []string{
		"Use C:\\Fixture\\owned.txt",
		"../fixture.txt",
		"Read config.yaml",
		"git status",
		"Code follows.\n```text\nFixture file data",
		"Code follows.\n~~~text\nFixture file data\n~~~",
		"\u0000hidden data",
	} {
		if got := lastSaidLine(text); got != "" {
			t.Errorf("non-prose reached the list: %q", got)
		}
	}
	want := strings.Repeat("界", 120)
	if got := lastSaidLine("Go ahead with the fixture."); got != "Go ahead with the fixture." {
		t.Errorf("ordinary prose was not retained: %q", got)
	}
	if got := lastSaidLine("First line.\n  " + strings.Repeat("界", 200) + "   "); got != want {
		t.Errorf("unicode final line did not stop at 120 code points: %q", got)
	}
	summary := Snapshot{Origin: "scheduled", Chat: []ChatEntry{
		{Type: "agent", Done: true, Text: "Fixture report."},
		{Type: "user", Text: "Private schedule prompt."},
		{Type: "tool", Done: true, Text: "Fixture tool result."},
		{Type: "agent", Done: false, Text: "Agent is still responding."},
	}}
	summary.recoverLastSaid()
	if summary.LastSaid != "Fixture report." {
		t.Errorf("recover picked a hidden or unfinished row: %q", summary.LastSaid)
	}
}
