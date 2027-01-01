package testdelivery

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"

	"harness/internal/config"
)

type recorder struct {
	testing.TB
	message string
}

func (r *recorder) Errorf(s string, args ...any) { r.message = fmt.Sprintf(s, args...) }

func TestEachServerHasItsOwnDestinationAndNamesALateEscape(t *testing.T) {
	a, b := config.Defaults(t.TempDir()), config.Defaults(t.TempDir())
	r := &recorder{TB: t}
	get := Guard(r, func() config.Config { return a })
	other := Guard(t, func() config.Config { return b })
	if get().Deliver.ExchangeFolder == other().Deliver.ExchangeFolder || get().Deliver.ExchangeFolder == homeFolder(t) {
		t.Fatal("expected isolated folders")
	}
	if get().Deliver.Mode != config.DeliverModeBoth || r.message != "" {
		t.Fatal("unexpected guard on test folder")
	}
	a.Deliver.ExchangeFolder = filepath.Join(homeFolder(t), "nested")
	if get().Deliver.Mode != config.DeliverModeChips || !strings.Contains(r.message, t.Name()) {
		t.Fatal("missing failure naming the test")
	}
}

// A new test manager must use the same guard, even outside the web fixtures.
func TestDeliveryFixturesUseGuard(t *testing.T) {
	for _, dir := range []string{"internal", "cmd"} {
		err := filepath.WalkDir(filepath.Join("..", "..", dir), func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() || !strings.HasSuffix(path, "_test.go") {
				return nil
			}
			set := token.NewFileSet()
			file, err := parser.ParseFile(set, path, nil, parser.ImportsOnly)
			if err != nil {
				return err
			}
			alias := ""
			for _, imp := range file.Imports {
				if strings.Trim(imp.Path.Value, "\x22\x60") == "harness/internal/delivery" {
					alias = "delivery"
					if imp.Name != nil {
						alias = imp.Name.Name
					}
				}
			}
			if alias == "" && file.Name.Name != "delivery" {
				return nil
			}
			file, err = parser.ParseFile(set, path, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			for _, decl := range file.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok {
					continue
				}
				ast.Inspect(fn, func(node ast.Node) bool {
					call, ok := node.(*ast.CallExpr)
					if !ok {
						return true
					}
					switch fun := call.Fun.(type) {
					case *ast.Ident:
						if (file.Name.Name != "delivery" && alias != ".") || fun.Name != "New" {
							return true
						}
					case *ast.SelectorExpr:
						id, ok := fun.X.(*ast.Ident)
						if !ok || alias == "" || id.Name != alias || fun.Sel.Name != "New" {
							return true
						}
					default:
						return true
					}
					if len(call.Args) == 2 {
						if wrap, ok := call.Args[1].(*ast.CallExpr); ok {
							if sel, ok := wrap.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Guard" {
								return true
							}
						}
					}
					t.Errorf("%s: %s needs testdelivery.Guard", set.Position(call.Pos()), fn.Name)
					return true
				})
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}
