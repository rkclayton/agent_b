package main

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
	"unicode/utf8"

	"harness/internal/config"
	"harness/internal/tools"
)

type schemaTypes35v map[string]map[string]bool

// Walk JSON rather than Go representations: properties inside arrays, union
// branches, definitions and typed maps all reach the model in the same form.
func walkSchema35v(schema map[string]any, path string, visit func(string, map[string]any)) {
	for key, value := range schema {
		switch key {
		case "properties", "patternProperties":
			properties, _ := value.(map[string]any)
			for name, property := range properties {
				node, _ := property.(map[string]any)
				next := name
				if path != "" {
					next = path + "." + name
				}
				visit(next, node)
				walkSchema35v(node, next, visit)
			}
		case "$defs", "definitions", "dependentSchemas":
			defs, _ := value.(map[string]any)
			for _, def := range defs {
				node, _ := def.(map[string]any)
				walkSchema35v(node, path, visit)
			}
		case "items", "additionalProperties", "oneOf", "anyOf", "allOf", "prefixItems", "if", "then", "else", "contains", "not":
			switch child := value.(type) {
			case map[string]any:
				walkSchema35v(child, path, visit)
			case []any:
				for _, entry := range child {
					node, _ := entry.(map[string]any)
					walkSchema35v(node, path, visit)
				}
			}
		}
	}
}

// Recognize explicit prose references. Generic phrases such as "this tool"
// and the names of programs or HTTP methods need no entry in the registry.
var (
	namedRef35v  = regexp.MustCompile(`(?i)\b(tool|argument|parameter) named ([a-z][a-z0-9_]*(?:\.[a-z][a-z0-9_]*)*)\b`)
	beforeRef35v = regexp.MustCompile("(?i)\\b(tool|argument|parameter)\\s+(?:named\\s+)?[`']([a-z][a-z0-9_.]*)[`']")
	afterRef35v  = regexp.MustCompile("(?i)[`']([a-z][a-z0-9_.]*)[`']\\s+(tool|argument|parameter)\\b")
)

func checkRefs35v(tool, description string, catalog schemaTypes35v) []string {
	var bad []string
	check := func(kind, name string) {
		if strings.EqualFold(kind, "tool") {
			if catalog[name] == nil {
				bad = append(bad, "unknown tool "+name)
			}
			return
		}
		dest, field := tool, name
		if head, tail, ok := strings.Cut(name, "."); ok && catalog[head] != nil {
			dest, field = head, tail
		}
		if !catalog[dest][field] {
			bad = append(bad, "unknown argument "+name)
		}
	}
	for _, r := range beforeRef35v.FindAllStringSubmatch(description, -1) {
		check(r[1], r[2])
	}
	for _, r := range namedRef35v.FindAllStringSubmatch(description, -1) {
		check(r[1], r[2])
	}
	for _, r := range afterRef35v.FindAllStringSubmatch(description, -1) {
		check(r[2], r[1])
	}
	return bad
}

// Standard operations, chart types, units and language names are their own
// labels. Domain-specific choices such as result provenance need an explanation.
var plainEnums35v = strings.Fields("GET HEAD POST PUT PATCH DELETE read write create update pause resume run remove start list wait kill append replace content name definition references outline symbols powershell python javascript bash shell cmd pending doing done day week month sum count file directory local global table bar line pie summary before_after trend comparison status timeline calendar kpi scatter area heatmap histogram map")

func checkArgument35v(tool, path string, node map[string]any, catalog schemaTypes35v) string {
	description, _ := node["description"].(string)
	if strings.TrimSpace(description) == "" {
		return "description missing"
	}
	if values, ok := node["enum"].([]any); ok {
		remainder := strings.ToLower(description)
		var opaque string
		for _, raw := range values {
			value := fmt.Sprint(raw)
			remainder = strings.ReplaceAll(remainder, strings.ToLower(value), " ")
			if !slices.Contains(plainEnums35v, value) {
				opaque = value
				if !strings.Contains(strings.ToLower(description), strings.ToLower(value)) {
					return "explain enum " + value
				}
			}
		}
		if opaque != "" {
			words := strings.FieldsFunc(remainder, func(r rune) bool { return r < 'a' || r > 'z' })
			// A list of tokens alone leaves their meanings unexplained.
			if !slices.ContainsFunc(words, func(word string) bool {
				return !slices.Contains([]string{"mode", "one", "of", "either", "or", "and", "choose", "select", "values", "allowed", "options", "use", "the", "a", "an"}, word)
			}) {
				return "explain enum " + opaque
			}
		}
	}
	return strings.Join(checkRefs35v(tool, description, catalog), ", ")
}

func TestEveryOfferedArgumentIsExplained35v(t *testing.T) {
	cfg := config.Defaults(t.TempDir())
	shell := tools.NewShell(cfg.Shell)
	fetch := tools.NewFetch(cfg.Tools.Fetch)
	registry := registeredToolCatalog(&cfg, tools.NewFileIdentity(nil), tools.NewFileCoordinator(nil, nil, nil), catalogBindings{
		shell: shell, fetch: fetch, remember: tools.NewRemember(nil, nil), recall: tools.NewRecall(nil, nil), delegate: tools.NewDelegate(),
		service: tools.NewCallService(nil), image: tools.NewImage(), process: tools.NewProcess(shell), code: tools.NewCode(nil),
	})
	enabled := map[string]bool{}
	for name := range registry.AllSchemas() {
		enabled[name] = true
	}
	block := registry.Schemas(enabled, 32768)
	raw, err := json.Marshal(block)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("tools block %d bytes; %d estimated tokens", len(raw), int(math.Ceil(float64(utf8.RuneCount(raw))*1.1/3.6)))
	if path := os.Getenv("AGENTB_SCHEMA_EVIDENCE"); path != "" {
		if err := os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
	}

	type form struct {
		name, description string
		params            map[string]any
	}
	var forms []form
	normalize := func(v any) map[string]any {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err = json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	offer := func(schemas []any) {
		for _, raw := range schemas {
			function := normalize(raw)["function"].(map[string]any)
			forms = append(forms, form{function["name"].(string), function["description"].(string), function["parameters"].(map[string]any)})
		}
	}
	offer(block)
	offer(registry.Schemas(enabled, 4096))
	offer(tools.ScopeReadGrant(registry.Schemas(enabled, 32768), "inventory"))
	for _, name := range registry.Names(enabled) {
		tool, _ := registry.Tool(name)
		forms = append(forms, form{name, tool.Description(), normalize(tool.Schema())})
	}
	// The read-file tool also exposes a schema for the negotiated model window.
	read := tools.NewReadFile(cfg.Tools.ReadFile)
	for _, window := range []int{4096, 32768} {
		forms = append(forms, form{read.Name(), read.Description(), normalize(read.SchemaForWindow(window))})
	}
	catalog := schemaTypes35v{}
	for _, f := range forms {
		if catalog[f.name] == nil {
			catalog[f.name] = map[string]bool{}
		}
		walkSchema35v(f.params, "", func(path string, _ map[string]any) { catalog[f.name][path] = true })
	}
	failures := map[string]bool{}
	for _, f := range forms {
		for _, issue := range checkRefs35v(f.name, f.description, catalog) {
			failures[f.name+": "+issue] = true
		}
		walkSchema35v(f.params, "", func(path string, n map[string]any) {
			if issue := checkArgument35v(f.name, path, n, catalog); issue != "" {
				failures[f.name+"."+path+": "+issue] = true
			}
		})
	}
	rows := make([]string, 0, len(failures))
	for row := range failures {
		rows = append(rows, row)
	}
	sort.Strings(rows)
	for _, row := range rows {
		t.Error(row)
	}
}

func TestArgumentContractRejectsBrokenSchema35v(t *testing.T) {
	catalog := schemaTypes35v{"sample": {"rows.value": true}}
	want := map[string]string{"missing": "description missing", "mode": "explain enum q7", "wrong": "unknown tool absent", "other": "unknown argument absent"}
	fields := map[string]any{"missing": map[string]any{"type": "string"}, "mode": map[string]any{"description": "Choose a mode", "enum": []any{"q7"}}, "wrong": map[string]any{"description": "Use the 'absent' tool"}, "other": map[string]any{"description": "Set argument 'absent'"}}
	fields["labels"] = map[string]any{"description": "Choose either q7 or k4", "enum": []any{"q7", "k4"}}
	want["labels"] = "explain enum k4"
	fields["named"] = map[string]any{"description": "Use the tool named missing_tool"}
	want["named"] = "unknown tool missing_tool"
	tree := map[string]any{"properties": map[string]any{"rows": map[string]any{"description": "Input rows", "items": map[string]any{"properties": fields}}}}
	walkSchema35v(tree, "", func(path string, n map[string]any) {
		key := strings.TrimPrefix(path, "rows.")
		issue := checkArgument35v("sample", path, n, catalog)
		if issue != want[key] {
			t.Errorf("%s: %q, want %q", path, issue, want[key])
		}
		delete(want, key)
	})
	if len(want) > 0 {
		t.Fatalf("missed nested fields %v", want)
	}
}
