package web

import (
	"testing"
	"time"
)

func TestBusyAgentSkillUndo(t *testing.T) {
	s, a, _ := twoAgents(t)
	dir := s.agentNetworkDir()
	l := &s.agentNet.log
	if _, _, err := s.ChangeSkillFor(t.Context(), a, "write", "Beta", "pdf-report", "---\nname: pdf-report\ndescription: Build a report.\n---\nUse the sheet.\n", "Friday"); err != nil {
		t.Fatal(err)
	}
	entries, _ := l.shown(dir)
	id := entries[0].ID
	// A fresh process must retain older on-disk entries without migrating IDs.
	l = &agentNetworkLog{}
	for range agentNetworkEntries {
		l.add(dir, agentNetworkEntry{Kind: "job", AgentID: "alpha"})
	}
	if err := s.undoSkillChange(t.Context(), id); err != nil {
		t.Fatal("lost Undo after jobs", err)
	}
	start := time.Now()
	for range agentNetworkEntries {
		l.add(dir, agentNetworkEntry{Kind: "skill", AgentID: "alpha"})
	}
	entries, _ = l.list(dir, 2*agentNetworkEntries)
	if len(entries) != 2*agentNetworkEntries {
		t.Fatal(len(entries))
	}
	if _, err := l.read(dir, id); err == nil {
		t.Fatal("201st skill kept")
	}
	t.Log("200 jobs plus 200 changes", time.Since(start))
}
