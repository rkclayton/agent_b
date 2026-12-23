package score

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

func facts(speed float64, first int64, context, tools int, memory float64) Facts {
	return Facts{TokensPerSecond: speed, FirstAnswerMS: first, ContextTokens: context, ToolCalls: tools, MemoryLeftBytes: int64(memory * gib), PromptTokens: 1500}
}

func TestAScoreFollowsItsFiveMeasurements3cx(t *testing.T) {
	good := Of(facts(70, 400, 131072, 10, 12))
	if good.Score != 100 || good.Suggestion != "" {
		t.Fatalf("everything at the top is %+v", good)
	}
	middling := Of(facts(19, 1400, 32768, 9, 1.2))
	if middling.Score < 40 || middling.Score >= 80 || middling.Suggestion == "" {
		t.Fatalf("the design's example is %+v", middling)
	}
	// strong elsewhere, but it cannot use tools: it must not read as usable
	toolless := Of(facts(70, 400, 131072, 0, 12))
	if toolless.Score >= 50 || !strings.Contains(toolless.Line, "tool use") {
		t.Fatalf("a model that cannot use tools is %+v", toolless)
	}
	poor := Of(facts(2, 45000, 4096, 8, .3))
	if poor.Score >= 25 || !strings.HasPrefix(poor.Line, "Poor.") {
		t.Fatalf("a hopeless PC is %+v", poor)
	}
	// better on any one factor never scores lower
	base := facts(10, 5000, 16384, 7, 2)
	for name, better := range map[string]Facts{"speed": facts(12, 5000, 16384, 7, 2), "first": facts(10, 4000, 16384, 7, 2), "context": facts(10, 5000, 32768, 7, 2), "tools": facts(10, 5000, 16384, 8, 2), "memory": facts(10, 5000, 16384, 7, 3)} {
		if Of(better).Score <= Of(base).Score {
			t.Errorf("a better %s did not raise the score", name)
		}
	}
}

func TestScoreBandsPutABorderInTheHigherBand3cx(t *testing.T) {
	top := Of(facts(80, 500, 262144, 10, 32)).Bands()
	if fmt.Sprint(top["speed"], top["first_answer"], top["context"], top["tools"], top["memory"], top["score"]) != "8 8 7 10 7 9" {
		t.Fatalf("bands at the upper borders: %v", top)
	}
	low := Of(facts(1.9, 60001, 4095, 0, .4)).Bands()
	if fmt.Sprint(low["speed"], low["first_answer"], low["context"], low["tools"], low["memory"]) != "0 0 0 0 0" {
		t.Fatalf("bands under the lowest borders: %v", low)
	}
	if (Facts{TokensPerSecond: 5, FirstAnswerMS: 5, ContextTokens: 5, MemoryLeftBytes: -1}).Known() {
		t.Fatal("a factor that was not measured counted as known")
	}
}

func TestTheScoreDocumentStatesTheFormula3cx(t *testing.T) {
	body, err := os.ReadFile("../../docs/SCORE.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{fmt.Sprintf("Formula version: %d", Formula), "| Speed | 30%", "| First answer | 20%", "| Room to think | 15%", "| Tool use | 25%", "| Memory left | 10%"} {
		if !strings.Contains(string(body), want) {
			t.Errorf("docs/SCORE.md does not say %q", want)
		}
	}
}
