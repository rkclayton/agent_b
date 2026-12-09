package agent

import (
	"strings"
	"testing"
)

// Item 36r: a run the app ended is never told "you stopped it".
func TestPriorRunLineNamesTheAppNotHisStop36r(t *testing.T) {
	closed := priorRunLine("app_closed", "", "")
	ended := priorRunLine("app_ended", "the app ended while this run was in flight; its last record was at 2026-12-09T17:11:29Z", "")
	for _, line := range []string{closed, ended} {
		if strings.Contains(line, "you stopped it") {
			t.Fatalf("line = %q", line)
		}
	}
	if !strings.Contains(closed, "the app was closed") || !strings.Contains(ended, "the app ended while it worked") || !strings.Contains(ended, "17:11:29Z") {
		t.Fatalf("closed = %q ended = %q", closed, ended)
	}
	if canonicalTerminalReason("app_closed") != "application-closed" || canonicalTerminalReason("app_ended") != "application-closed" {
		t.Fatal("the two reasons are not application-closed")
	}
}
