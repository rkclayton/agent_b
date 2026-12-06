package events

import "testing"

// Item 343 check 5: a model's copy of the recovery record leaves its reply; its
// own prose, other JSON and text that only mentions the words stay.
func TestStripRecoveryEcho343(t *testing.T) {
	record := `{"version":1,"results":[{"id":"r1","state":"saved"}]}`
	echo := RecoveryNoteHeader + "\n" + record
	for name, test := range map[string]struct{ in, want string }{
		"echo alone":            {echo, ""},
		"prose then echo":       {"I read the file.\n\n" + echo, "I read the file."},
		"echo then prose":       {echo + "\nThe build passed.", "The build passed."},
		"two echoes":            {echo + "\n" + echo + "\nDone.", "Done."},
		"prose around echo":     {"First.\n" + echo + "\nSecond.", "First.\n\nSecond."},
		"header without record": {RecoveryNoteHeader + " is what the harness calls it.", RecoveryNoteHeader + " is what the harness calls it."},
		"other JSON":            {RecoveryNoteHeader + "\n{\"name\":\"x\"}", RecoveryNoteHeader + "\n{\"name\":\"x\"}"},
		"user words":            {"You asked about the [harness note] text; it is a marker.", "You asked about the [harness note] text; it is a marker."},
		"plain answer":          {"No recovery here.", "No recovery here."},
	} {
		if got := StripRecoveryEcho(test.in); got != test.want {
			t.Errorf("%s: got %q, want %q", name, got, test.want)
		}
	}
}
