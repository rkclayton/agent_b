package agent

import (
	"time"

	"harness/internal/llm"
	"harness/internal/session"
	"harness/internal/tools"
)

// Item 35u (f): a helper's model answers and tool calls are recorded with their times and
// sizes, so the parent's journal says where a helper's time went. Counts and times only:
// a tool's arguments and its result's text are never in a step. Bounded per helper.
const (
	helperStepsKept     = 200
	helperStepToolsKept = 64
)

type helperStepLog struct {
	steps   []tools.DelegateStep
	dropped int
	calls   int
	// results are the helper's own service results by call id, for aggregate and
	// ids_from; the oldest go first past the bound, and all go when the helper ends
	results      []helperKeptResult
	resultsBytes int
}

func (r *Runner) countHelperCall(childID string) {
	r.delegateMu.Lock()
	defer r.delegateMu.Unlock()
	if log := r.helperSteps[childID]; log != nil {
		log.calls++
	}
}

func (r *Runner) helperCallCount(childID string) int {
	r.delegateMu.Lock()
	defer r.delegateMu.Unlock()
	if log := r.helperSteps[childID]; log != nil {
		return log.calls
	}
	return 0
}

type helperKeptResult struct{ id, content string }

const (
	helperResultsKept      = 32
	helperResultsKeptBytes = 16 << 20
)

func (r *Runner) keepHelperResultContent(childID, callID, content string) {
	r.delegateMu.Lock()
	defer r.delegateMu.Unlock()
	log := r.helperSteps[childID]
	if log == nil || len(content) > helperResultsKeptBytes {
		return
	}
	log.results = append(log.results, helperKeptResult{id: callID, content: content})
	log.resultsBytes += len(content)
	for len(log.results) > helperResultsKept || log.resultsBytes > helperResultsKeptBytes {
		log.resultsBytes -= len(log.results[0].content)
		log.results = log.results[1:]
	}
}

// HelperResult is a helper's own retained service result by its call id (item 35u).
func (r *Runner) HelperResult(item *session.Session, id string) (string, bool) {
	if item == nil {
		return "", false
	}
	r.delegateMu.Lock()
	defer r.delegateMu.Unlock()
	log := r.helperSteps[item.ID]
	if log == nil {
		return "", false
	}
	for index := len(log.results) - 1; index >= 0; index-- {
		if log.results[index].id == id {
			return log.results[index].content, true
		}
	}
	return "", false
}

func (r *Runner) openHelperSteps(childID string) {
	r.delegateMu.Lock()
	defer r.delegateMu.Unlock()
	if r.helperSteps == nil {
		r.helperSteps = map[string]*helperStepLog{}
	}
	r.helperSteps[childID] = &helperStepLog{}
}

func (r *Runner) closeHelperSteps(childID string) {
	r.delegateMu.Lock()
	defer r.delegateMu.Unlock()
	delete(r.helperSteps, childID)
}

func (r *Runner) helperStepsOf(childID string) ([]tools.DelegateStep, int) {
	r.delegateMu.Lock()
	defer r.delegateMu.Unlock()
	log := r.helperSteps[childID]
	if log == nil {
		return nil, 0
	}
	out := make([]tools.DelegateStep, len(log.steps))
	for index, step := range log.steps {
		step.Tools = append([]tools.DelegateToolStep(nil), step.Tools...)
		out[index] = step
	}
	return out, log.dropped
}

func (r *Runner) recordHelperAnswer(childID string, turn int, started, firstOutput, ended time.Time, usage llm.Usage) {
	step := tools.DelegateStep{Turn: turn, PromptTokens: usage.PromptTokens, CachedTokens: usage.CachedTokens, OutputTokens: usage.CompletionTokens}
	if !firstOutput.IsZero() {
		step.FirstOutputMS = firstOutput.Sub(started).Milliseconds()
		if ended.After(firstOutput) {
			step.OutputMS = ended.Sub(firstOutput).Milliseconds()
		}
	} else if ended.After(started) {
		step.FirstOutputMS = ended.Sub(started).Milliseconds()
	}
	r.delegateMu.Lock()
	defer r.delegateMu.Unlock()
	log := r.helperSteps[childID]
	if log == nil {
		return
	}
	if len(log.steps) >= helperStepsKept {
		log.dropped++
		return
	}
	log.steps = append(log.steps, step)
}

func (r *Runner) recordHelperTool(childID string, call tools.DelegateToolStep) {
	r.delegateMu.Lock()
	defer r.delegateMu.Unlock()
	log := r.helperSteps[childID]
	if log == nil || len(log.steps) == 0 {
		return
	}
	step := &log.steps[len(log.steps)-1]
	if len(step.Tools) >= helperStepToolsKept {
		return
	}
	step.Tools = append(step.Tools, call)
}
