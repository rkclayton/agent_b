package projection

import (
	"fmt"
	"testing"
	"time"
)

func TestRecentPatchesBound(t *testing.T) {
	s := NewStore()
	cursor := func(i int) Cursor { return Cursor{Generation: "a", Offset: int64(i)} }
	start := time.Now()
	for n := 0; n < recentChats+1; n++ {
		id := fmt.Sprint(n)
		for i := 0; i < recentDepth+1; i++ {
			s.recent.add(Patch{SessionID: id, PreviousCursor: cursor(i), Cursor: cursor(i + 1), Operations: []Operation{{Value: make([]byte, recentBytes-64)}}})
		}
	}
	if len(s.recent.chains) != recentChats || s.recent.chains["0"] != nil {
		t.Fatal("chat bound")
	}
	for id := range s.recent.chains {
		if n := len(s.RecentPatches(id, cursor(1), cursor(recentDepth+1))); n != recentDepth {
			t.Fatal(n)
		}
		if s.RecentPatches(id, cursor(0), cursor(recentDepth+1)) != nil {
			t.Fatal("partial chain")
		}
	}
	t.Logf("%d full slots, %d budgeted bytes, fill and read %s", recentDepth*recentChats, recentDepth*recentChats*recentBytes, time.Since(start))
	s.recent.add(Patch{SessionID: "1", PreviousCursor: cursor(33), Cursor: cursor(34), Operations: []Operation{{Value: make([]byte, recentBytes)}}})
	if s.RecentPatches("1", cursor(32), cursor(34)) != nil {
		t.Fatal("oversize gap")
	}
	s.Delete("1")
	if s.RecentPatches("1", cursor(32), cursor(33)) != nil {
		t.Fatal("deleted chat")
	}
}
