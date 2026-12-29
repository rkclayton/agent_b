package agent

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
)

const behaviourInventoryStart = "\n<!-- inventory\n"

var browserTimers = regexp.MustCompile(`\b(setTimeout|setInterval)\s*\(`)

func TestBehaviourInventory(t *testing.T) {
	root := os.DirFS(filepath.Join("..", ".."))
	page, err := fs.ReadFile(root, "docs/BEHAVIOUR.md")
	if err != nil {
		t.Fatal(err)
	}
	_, inventory, found := strings.Cut(strings.ReplaceAll(string(page), "\r\n", "\n"), behaviourInventoryStart)
	if !found {
		t.Fatal("behaviour page has no source inventory")
	}
	inventory, _, _ = strings.Cut(inventory, "\n-->")
	want := strings.Split(strings.TrimSpace(inventory), "\n")
	got, err := behaviourInventory(root)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(want, got) {
		t.Fatalf("behaviour inventory differs from the page; review the call sites:\n%s", strings.Join(got, "\n"))
	}
}

func behaviourInventory(root fs.FS) ([]string, error) {
	var rows []string
	for _, scope := range []string{"cmd/harness", "internal", "web/js"} {
		err := fs.WalkDir(root, scope, func(path string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() || strings.HasSuffix(path, "_test.go") || strings.Contains(path, "/testdata/") {
				return err
			}
			counts := map[string]int{}
			switch {
			case strings.HasSuffix(path, ".go"):
				data, err := fs.ReadFile(root, path)
				if err != nil {
					return err
				}
				file, err := parser.ParseFile(token.NewFileSet(), path, data, parser.SkipObjectResolution)
				if err != nil {
					return err
				}
				packages := map[string]string{}
				for _, spec := range file.Imports {
					name, _ := strconv.Unquote(spec.Path.Value)
					alias := filepath.Base(name)
					if spec.Name != nil {
						alias = spec.Name.Name
					}
					packages[alias] = name
				}
				ast.Inspect(file, func(node ast.Node) bool {
					if call, ok := node.(*ast.CallExpr); ok {
						if selector, ok := call.Fun.(*ast.SelectorExpr); ok {
							var pkg string
							if ident, ok := selector.X.(*ast.Ident); ok {
								pkg = packages[ident.Name]
							}
							if kind := behaviourKind(path, pkg, selector.Sel.Name); kind != "" {
								counts[kind]++
							}
						}
					}
					return true
				})
			case strings.HasSuffix(path, ".js") && !strings.HasSuffix(path, ".test.js"):
				data, err := fs.ReadFile(root, path)
				if err != nil {
					return err
				}
				counts["timer"] = len(browserTimers.FindAllIndex(data, -1))
			}
			for kind, count := range counts {
				if count > 0 {
					rows = append(rows, fmt.Sprintf("%s %s %d", kind, path, count))
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	slices.Sort(rows)
	return rows, nil
}

func behaviourKind(path, pkg, method string) string {
	if pkg == "time" && slices.Contains([]string{"NewTicker", "Tick", "NewTimer", "After", "AfterFunc"}, method) {
		return "timer"
	}
	if pkg == "os" && slices.Contains([]string{"WriteFile", "Create", "CreateTemp", "OpenFile", "Mkdir", "MkdirAll", "Rename", "Remove", "RemoveAll"}, method) ||
		pkg == "golang.org/x/sys/windows/registry" && method == "CreateKey" {
		return "write"
	}
	if slices.Contains([]string{"Chat", "ChatStream", "ChatStreamStatus", "Tokenize", "ApplyTemplate", "Props", "PropsForModel", "Models", "ModelCatalog", "Images", "ProbeImages", "DoJSON"}, method) ||
		method == "Do" && (strings.HasPrefix(path, "internal/probe/") || strings.HasPrefix(path, "internal/llm/")) {
		return "model"
	}
	return ""
}

func TestBehaviourInventoryRequiresNewCallSitesToBeListed(t *testing.T) {
	for kind, call := range map[string]string{
		"model": "client.Chat(ctx, request)",
		"timer": "time.NewTicker(interval)",
		"write": "os.WriteFile(path, data, 0600)",
	} {
		t.Run(kind, func(t *testing.T) {
			root := fstest.MapFS{
				"cmd/harness":         {Mode: fs.ModeDir},
				"web/js":              {Mode: fs.ModeDir},
				"internal/fixture.go": {Data: []byte("package fixture\nimport (\"time\"; \"os\")\nfunc automate() { " + call + " }\n")},
			}
			calls, err := behaviourInventory(root)
			if err != nil || !slices.Equal(calls, []string{kind + " internal/fixture.go 1"}) {
				t.Fatalf("new %s call was not rejected until listed: %v %v", kind, calls, err)
			}
		})
	}
}
