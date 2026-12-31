package agent

import (
	"context"
	"harness/internal/llm"
	"testing"
)

func TestHandOffTransportCause(t *testing.T) {
	x := &runState{}
	record := x.compactionFailure("summary", &llm.TransportError{Kind: llm.TransportStream, Err: context.DeadlineExceeded}, false)
	if record.Cause != "timeout" || record.Reason != "transient" || record.Stage != "summary" {
		t.Fatal(record)
	}
	t.Log(record.Stage, record.Cause, record.Recovery)
}
