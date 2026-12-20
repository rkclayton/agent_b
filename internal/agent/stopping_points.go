package agent

import (
	"strings"
	"sync"
)

// Item 36n (i): MONITORING, no behaviour. A run's end record counts the points inside it where
// a run could have stopped, so whether "a reply with no tool call" is a reliable stopping point
// can be measured before anything is built on it. Counts and whole percents only; nothing of a
// chat's text.
type stoppingPoints struct {
	RepliesWithoutToolCall int   `json:"replies_without_tool_call"` // replies with no tool call that did not end the run
	WordsBesideToolCall    int   `json:"words_beside_tool_call"`
	TodoDone               int   `json:"todo_done"`
	CommandOKAfterEdit     int   `json:"command_ok_after_edit"` // a command that succeeded directly after an edit
	SharesPct              []int `json:"shares_pct"`            // the context's share of the usable window at each
	HelpersKept            int   `json:"-"`
	HelpersCancelled       int   `json:"-"`
	advice                 map[string]any
	lastWasEdit            bool
	todoDone               int
	// item 36s (e): each tool offered in the run and whether it was called at least once; tool
	// names are fixed words, and the set is bounded by the registry
	toolsCalled map[string]bool
}

func (p *stoppingPoints) offered(names []string) {
	if p.toolsCalled == nil {
		p.toolsCalled = map[string]bool{}
	}
	for _, name := range names {
		if _, seen := p.toolsCalled[name]; !seen {
			p.toolsCalled[name] = false
		}
	}
}

// toolsCalledRecord is the run-end record's per-tool list: offered tools, true when called.
func (p stoppingPoints) toolsCalledRecord() map[string]bool {
	out := make(map[string]bool, len(p.toolsCalled))
	for name, called := range p.toolsCalled {
		out[name] = called
	}
	return out
}

// maxStoppingShares bounds the list of shares one run records.
const maxStoppingShares = 64

func (p *stoppingPoints) at(share int) {
	if len(p.SharesPct) < maxStoppingShares {
		p.SharesPct = append(p.SharesPct, share)
	}
}

func (p stoppingPoints) record() map[string]any {
	shares := p.SharesPct
	if shares == nil {
		shares = []int{}
	}
	return map[string]any{"replies_without_tool_call": p.RepliesWithoutToolCall, "words_beside_tool_call": p.WordsBesideToolCall,
		"todo_done": p.TodoDone, "command_ok_after_edit": p.CommandOKAfterEdit, "shares_pct": shares}
}

// afterTool counts a to-do list that marks more items done, and a command that succeeded
// directly after an edit.
func (p *stoppingPoints) afterTool(name string, args map[string]any, ok bool, share int) {
	if _, offered := p.toolsCalled[name]; offered {
		p.toolsCalled[name] = true
	}
	switch name {
	case "todo":
		done := 0
		items, _ := args["items"].([]any)
		for _, item := range items {
			if fields, _ := item.(map[string]any); fields != nil && fields["status"] == "done" {
				done++
			}
		}
		if ok && items != nil {
			if done > p.todoDone {
				p.TodoDone += done - p.todoDone
				p.at(share)
			}
			p.todoDone = done
		}
	case "shell", "run_script", "process":
		if ok && p.lastWasEdit {
			p.CommandOKAfterEdit++
			p.at(share)
		}
	}
	p.lastWasEdit = ok && (name == "edit_file" || name == "write_file")
}

// afterReply counts a reply that carries words beside its tool calls.
func (p *stoppingPoints) afterReply(content string, toolCalls int, share int) {
	if toolCalls > 0 && strings.TrimSpace(content) != "" {
		p.WordsBesideToolCall++
		p.at(share)
	}
}

// shareOfUsable is the context's share of the usable window, in whole percents.
func (x *runState) shareOfUsable() int {
	window := x.budget.Ceiling
	if window <= 0 {
		window = x.budget.NCtx
	}
	room := window - fixedContextTokens(x.budget)
	if room <= 0 {
		return 0
	}
	return guardedPromptTokens(x.budget) * 100 / room
}

// stoppingStore keeps a finished main run's counts until its end record is published.
type stoppingStore struct {
	mu   sync.Mutex
	runs map[string]stoppingPoints
}

// maxStoppingRuns bounds the store; a run whose record was never taken is dropped with the rest.
const maxStoppingRuns = 256

func (s *stoppingStore) keep(sessionID, runID string, points stoppingPoints) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.runs == nil || len(s.runs) >= maxStoppingRuns {
		s.runs = map[string]stoppingPoints{}
	}
	s.runs[sessionID+"\x00"+runID] = points
}

func (s *stoppingStore) take(sessionID, runID string) (stoppingPoints, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	points, ok := s.runs[sessionID+"\x00"+runID]
	delete(s.runs, sessionID+"\x00"+runID)
	return points, ok
}
