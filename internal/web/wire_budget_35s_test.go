package web

import (
	"bytes"
	"crypto/rand"
	"testing"
)

type budgetedSink struct{ budget int }

func (budgetedSink) Deliver([]byte) error         { return nil }
func (s budgetedSink) UnitBudget(waits bool) int { return s.budget }

// Item 35s: the PC's parts follow the phone's limit on the direct route. A phone that
// takes less than appWireMax gets parts no larger than its budget; one that takes more,
// or a route with no stated limit, keeps appWireMax; the parts reassemble byte-identical.
func TestPartsFollowThePhonesLimit35s(t *testing.T) {
	unit := make([]byte, 7<<20)
	_, _ = rand.Read(unit)
	for _, c := range []struct {
		sink deviceSink
		want int
	}{
		{budgetedSink{196202}, 196202},
		{budgetedSink{3931754}, appWireMax},
		{budgetedSink{0}, appWireMax},
		{deviceSinkFunc(func([]byte) error { return nil }), appWireMax},
	} {
		budget := wireBudget(c.sink)
		if budget != c.want {
			t.Fatalf("%T %+v: budget %d, want %d", c.sink, c.sink, budget, c.want)
		}
		parts, err := appSplit(unit, budget)
		if err != nil {
			t.Fatal(err)
		}
		for index, part := range parts {
			if len(part) > budget {
				t.Fatalf("part %d is %d bytes, over %d", index, len(part), budget)
			}
		}
		whole, err := appReassemble(parts)
		if err != nil || !bytes.Equal(whole, unit) {
			t.Fatalf("budget %d: the parts do not reassemble: %v", budget, err)
		}
	}
}
