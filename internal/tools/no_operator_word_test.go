package tools

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"harness/internal/config"
)

// Item 34u: nothing the model receives says "operator", in any case or form.
// Every registered tool's description and schema text is what the model reads
// about the tool; identifiers inside the code are untouched.
func TestNoOperatorWordInToolText34u(t *testing.T) {
	cfg := config.Defaults(t.TempDir())
	shell := NewShell(cfg.Shell)
	fetch := NewFetch(cfg.Tools.Fetch)
	coordinator := NewFileCoordinator(nil, nil, nil)
	all := []Tool{
		NewReadFile(cfg.Tools.ReadFile), NewListDir(cfg.Tools.ListDir), NewWriteFile(coordinator), NewEditFile(coordinator),
		NewSearch(NewGrep(cfg.Tools.Grep, cfg.Tools.ListDir), NewGlob(cfg.Tools.FindFiles)),
		shell, NewRemember(nil, nil), NewRecall(nil, nil), fetch, NewWebSearch(fetch, cfg.Tools.WebSearch),
		NewRunScript(shell), NewCallService(map[string]config.Service{"inventory": {BaseURL: "http://127.0.0.1:9", Auth: "none"}}), NewDelegate(),
		NewCronjob(nil), NewImage(), NewTodo(), NewAsk(), NewProcess(shell), NewCode(nil), NewVisualization(nil),
	}
	word := regexp.MustCompile(`(?i)operator`)
	for _, tool := range all {
		if tool.Name() == "delegate" && !strings.HasPrefix(tool.Description(), "Start a helper for a side task whose result you need but whose contents you don't: mapping a large file, finding every use of something, summarising a log, a review or a test. It reads in its own context and returns a short answer, which keeps yours small. Once you hand files to a helper, use its answer instead of reading them yourself. On this chat's model it runs no faster than you; set model to a different server to work in parallel.") {
			t.Fatal("delegate description lacks the helper context guidance")
		}
		schema, err := json.Marshal(tool.Schema())
		if err != nil {
			t.Fatal(err)
		}
		for part, text := range map[string]string{"description": tool.Description(), "schema": string(schema)} {
			if match := word.FindString(text); match != "" {
				t.Errorf("%s %s says %q: %s", tool.Name(), part, match, text)
			}
		}
	}
}
