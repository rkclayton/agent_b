package session

import (
	"testing"

	"harness/internal/config"
)

func TestModelSwitchNamesBothModels3cv(t *testing.T) {
	all := map[string]*config.Connection{
		"a": {ID: "a", Label: "Desk", Model: "qwen3-coder"},
		"b": {ID: "b", Label: "Rack", Model: `C:\models\gpt-oss-120b`},
		"c": {ID: "c", Label: "Spare", Model: "qwen3-coder"},
		"d": {ID: "d", Label: "Unnamed"},
	}
	r := &Registry{connections: func(id string) (*config.Connection, bool) { value, ok := all[id]; return value, ok }}
	for _, test := range []struct{ from, to, want string }{
		{"a", "b", "Model · qwen3-coder → gpt-oss-120b"},
		{"a", "c", "Model · Desk → Spare"},
		{"b", "d", "Model · gpt-oss-120b → Unnamed"},
		{"gone", "a", "Model · Old label → qwen3-coder"},
		{"a", "a", ""}, {"", "a", ""},
	} {
		before := Snapshot{ConnectionID: test.from, BConnection: "Old label", ModelTurns: 1}
		if got := r.modelSwitch(before, all[test.to]); got != test.want {
			t.Errorf("%s to %s: %q, want %q", test.from, test.to, got, test.want)
		}
	}
	if got := r.modelSwitch(Snapshot{ConnectionID: "a"}, all["b"]); got != "" {
		t.Errorf("a chat that has not started says %q", got)
	}
}
