package tools

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestToolMessagesUseCurrentSearchName35i(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("could not find tools sources: %v", err)
	}
	positions := token.NewFileSet()
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		source, err := parser.ParseFile(positions, file, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, declaration := range source.Decls {
			ast.Inspect(declaration, func(node ast.Node) bool {
				switch part := node.(type) {
				case *ast.FuncDecl:
					// These internal implementations keep their legacy registration names.
					return part.Name.Name != "Name" || (file != "grep.go" && file != "glob.go")
				case *ast.ValueSpec:
					// Input aliases preserve saved calls and never appear in descriptions.
					return file != "search.go" || len(part.Names) != 1 || part.Names[0].Name != "searchAliases"
				case *ast.BasicLit:
					if part.Kind == token.STRING {
						value, _ := strconv.Unquote(part.Value)
						for _, retired := range []string{"search_text", "find_files"} {
							if strings.Contains(value, retired) {
								t.Errorf("%s uses the retired search name %s", positions.Position(part.Pos()), retired)
							}
						}
					}
				}
				return true
			})
		}
	}
}
