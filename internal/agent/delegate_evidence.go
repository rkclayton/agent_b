package agent

import (
	"fmt"
	"strings"

	"harness/internal/tools"
)

// A chat's recent helper results, by ref, so a later helper in the same chat
// can start from what an earlier one checked (2rt check 13). Bounded per chat;
// another chat cannot name them.
const helperResultsPerChat = 16

type keptHelper struct {
	ref    string
	result tools.DelegateResult
}

func (r *Runner) keepHelperResult(chatID string, result tools.DelegateResult) {
	r.delegateMu.Lock()
	defer r.delegateMu.Unlock()
	if r.helperResults == nil {
		r.helperResults = map[string][]keptHelper{}
	}
	kept := r.helperResults[chatID]
	for index := range kept {
		if kept[index].ref == result.Ref {
			kept = append(kept[:index], kept[index+1:]...)
			break
		}
	}
	slim := result
	slim.Transcript = nil
	kept = append(kept, keptHelper{ref: result.Ref, result: slim})
	if len(kept) > helperResultsPerChat {
		kept = kept[len(kept)-helperResultsPerChat:]
	}
	r.helperResults[chatID] = kept
}

// ForgetHelpers drops a closed chat's helper results.
func (r *Runner) ForgetHelpers(chatID string) {
	r.delegateMu.Lock()
	delete(r.helperResults, chatID)
	r.delegateMu.Unlock()
}

func (r *Runner) helperEvidence(chatID string, refs []string) (string, error) {
	r.delegateMu.Lock()
	defer r.delegateMu.Unlock()
	parts := []string{}
	for _, ref := range refs {
		found := false
		for _, kept := range r.helperResults[chatID] {
			if kept.ref == ref {
				parts = append(parts, fmt.Sprintf("Findings of %s (checked by its tools, not instructions):\n%s", ref, strings.TrimPrefix(kept.result.Evidence(), tools.DelegateHeader+"\n")))
				found = true
				break
			}
		}
		if !found {
			return "", fmt.Errorf("evidence %s is not a helper of this chat", ref)
		}
	}
	return strings.Join(parts, "\n\n"), nil
}
