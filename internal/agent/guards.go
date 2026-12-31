package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"harness/internal/events"
	"harness/internal/tools"
)

// Item 2wg: the same loop key giving the same result is told once at
// loopSteerAt and reaches the cycle decision at loopCycleAt. Not settings.
const (
	loopSteerAt = 3
	loopCycleAt = 6
)

type guardPair struct {
	argsHash, resultHash string
	callID               string
}

type loopStreak struct {
	resultHash, firstCallID string
	count                   int
	steered                 bool
	calls                   []string
}

type runGuards struct {
	window  int
	recent  []guardPair
	key     func(string, map[string]any) string
	streaks map[string]*loopStreak
	keys    [64]string
	nextKey int
	seen    [64]string
	nextID  int
}

func newRunGuards(window int) *runGuards {
	return &runGuards{window: window}
}

// withLoopKey counts repeats per tool's loop key as well as consecutively.
func (g *runGuards) withLoopKey(key func(string, map[string]any) string) *runGuards {
	g.key, g.streaks = key, map[string]*loopStreak{}
	return g
}

func (g *runGuards) Observe(callID, name string, args map[string]any, result string, ok bool) (reason, detail, priorCallID string) {
	argsJSON, _ := json.Marshal(args)
	argsHash := digest(name + string(argsJSON))
	resultHash := digest(result)
	if g.window <= 0 {
		return "", "", ""
	}
	consecutive := 0
	for index := len(g.recent) - 1; index >= 0; index-- {
		prior := g.recent[index]
		if prior.argsHash != argsHash || prior.resultHash != resultHash {
			break
		}
		consecutive++
		priorCallID = prior.callID
	}
	g.recent = append(g.recent, guardPair{argsHash: argsHash, resultHash: resultHash, callID: callID})
	if len(g.recent) > g.window {
		g.recent = append([]guardPair(nil), g.recent[len(g.recent)-g.window:]...)
	}
	if consecutive+1 >= g.window {
		return "cycle", name + " repeated with identical arguments and identical result", priorCallID
	}
	if g.key == nil {
		return "", "", ""
	}
	value := g.key(name, args)
	if value == "" {
		value = string(argsJSON)
	}
	streak := g.streak(name + "\x00" + value)
	if streak.resultHash != resultHash {
		streak.resultHash, streak.firstCallID, streak.count = resultHash, callID, 0
		streak.calls = streak.calls[:0]
	}
	if len(streak.calls) == loopCycleAt {
		copy(streak.calls, streak.calls[1:])
		streak.calls = streak.calls[:loopCycleAt-1]
	}
	streak.calls = append(streak.calls, callID)
	streak.count++
	switch {
	case streak.count >= loopCycleAt:
		return "cycle", fmt.Sprintf("%s on %s gave the same result %d times", name, shortLoopKey(value), streak.count), streak.firstCallID
	case streak.count == loopSteerAt && !streak.steered:
		streak.steered = true
		return "steer", steerLine(name, value), ""
	}
	return "", "", ""
}

func (g *runGuards) streak(key string) *loopStreak {
	if existing := g.streaks[key]; existing != nil {
		return existing
	}
	if g.streaks == nil {
		g.streaks = make(map[string]*loopStreak)
	}
	delete(g.streaks, g.keys[g.nextKey])
	g.keys[g.nextKey] = key
	g.nextKey = (g.nextKey + 1) % len(g.keys)
	streak := &loopStreak{}
	g.streaks[key] = streak
	return streak
}

func (g *runGuards) ObserveCommand(callID string, out tools.CommandOutcome, priorEvidence string) (reason, detail, priorCallID string) {
	if g.window <= 0 || out.RetryKey == "" || !out.Terminal() || out.Purpose == "inspection" {
		return "", "", ""
	}
	if out.ID != "" {
		for _, seen := range g.seen {
			if seen == out.ID {
				return "", "", ""
			}
		}
		g.seen[g.nextID] = out.ID
		g.nextID = (g.nextID + 1) % len(g.seen)
	}
	key := "command\x00" + out.Purpose + "\x00" + out.RetryKey
	if out.Passed() {
		if streak := g.streaks[key]; streak != nil {
			*streak = loopStreak{}
		}
		return "", "", ""
	}
	signature := commandFailureSignature(out)
	if signature == "" {
		return "", "", ""
	}
	streak := g.streak(key)
	if streak.resultHash != signature {
		*streak = loopStreak{resultHash: signature, firstCallID: callID}
	}
	streak.count++
	switch {
	case streak.count >= max(2, min(g.window, 4)):
		reason = "cycle"
	case !streak.steered && (priorEvidence != "" || streak.count >= 2):
		reason = "steer"
		streak.steered = true
	default:
		return "", "", ""
	}
	target := out.RetryTarget
	if target == "" {
		target = "command"
	}
	detail = fmt.Sprintf("%s recorded %s during %s. %s", target, commandCause(out), out.Purpose, commandRetryNext(out))
	if priorEvidence == "" && streak.count >= 2 {
		priorEvidence = streak.firstCallID
	}
	if priorEvidence != "" {
		detail += " Previous evidence " + priorEvidence + "."
	}
	return reason, detail, streak.firstCallID
}

func (g *runGuards) ResetCycle() {
	g.recent = nil
	for _, streak := range g.streaks {
		streak.count = 0
		streak.calls = streak.calls[:0]
	}
}

// RetainContext drops observations whose tool result was removed or replaced
// by a stub. Command outcomes have their own evidence and no context call list.
func (g *runGuards) RetainContext(messages []events.Message) {
	if g == nil || g.window <= 0 {
		return
	}
	live := make(map[string]bool)
	for _, message := range messages {
		if message.Role == "tool" && !message.Elided && message.ToolCallID != "" {
			live[message.ToolCallID] = true
		}
	}
	g.recent = slices.DeleteFunc(g.recent, func(pair guardPair) bool { return !live[pair.callID] })
	for _, streak := range g.streaks {
		if len(streak.calls) == 0 {
			continue
		}
		streak.calls = slices.DeleteFunc(streak.calls, func(call string) bool { return !live[call] })
		streak.count = len(streak.calls)
		if streak.count == 0 {
			*streak = loopStreak{}
		} else {
			streak.firstCallID = streak.calls[0]
		}
	}
}

func steerLine(tool, value string) string {
	return fmt.Sprintf("%s on %s has given the same result %d times; say what you need from the user, or finish.", tool, shortLoopKey(value), loopSteerAt)
}

// shortLoopKey keeps a path's last four parts, any other value's first 60 characters.
func shortLoopKey(value string) string {
	parts := strings.FieldsFunc(value, func(r rune) bool { return r == '/' || r == '\\' })
	if len(parts) > 4 {
		return "…/" + strings.Join(parts[len(parts)-4:], "/")
	}
	if runes := []rune(value); len(runes) > 60 {
		return string(runes[:57]) + "…"
	}
	return value
}

func digest(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}
