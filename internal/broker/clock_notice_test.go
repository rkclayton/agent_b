package broker

import (
	"harness/internal/direct"
	"strings"
	"testing"
)

func TestDirectClockNotice(t *testing.T) {
	for seconds, word := range map[int64]string{-45: "behind", 45: "ahead", 20: "", -20: ""} {
		c := &Client{status: Status{State: "phone connected"}}
		run := func(skew int64) {
			c.directDone(&directState{decided: make(chan struct{})}, direct.Result{Stage: direct.StageOffered, Class: direct.ClassPeerTimeout, RefusalReason: "direct_stale", ClockSkewS: skew})
		}
		run(seconds)
		got := c.Status().LastError
		if word == "" {
			if got != "" {
				t.Fatal(got)
			}
			continue
		}
		if !strings.Contains(got, "This PC's clock is 45 seconds "+word) || !strings.Contains(got, "Set time automatically") {
			t.Fatal(got)
		}
		run(-seconds)
		if c.Status().LastError != got {
			t.Fatal("repeated notice")
		}
		t.Log(got)
	}
}
