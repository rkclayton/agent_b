package tools

import (
	"go/ast"
	"go/parser"
	"go/token"
	"testing"
)

// Check the failure-producing entry points, including returns from edit's local
// fail closure. New forwarding helpers must be reviewed here as well.
func TestCoveredToolFailureDeclarations(t *testing.T) {
	files := map[string][]string{
		"read_file.go":       {"Call"},
		"edit_file.go":       {"Call"},
		"retained_read.go":   {"CallDetailed", "retained"},
		"shell_execution.go": {"Call", "CallDetailed", "CallAsOperator", "call", "callDirect", "waitShellProcess"},
		"run_script.go":      {"Call", "CallDetailed", "CallAsOperator", "call"},
	}
	for filename, functions := range files {
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, filename, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range functions {
			found := false
			for _, decl := range file.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Name.Name != name {
					continue
				}
				found = true
				for _, pos := range unclassifiedReturns(fn, filename == "retained_read.go" && name == "CallDetailed") {
					t.Errorf("%s: declare the failure class or audit the forwarded result", fset.Position(pos))
				}
			}
			if !found {
				t.Errorf("missing covered function %s in %s", name, filename)
			}
		}
	}
}

func TestCoveredToolFailureDeclarationsNegativeControl(t *testing.T) {
	src := "package tools\nfunc call() CallDetail { return CallDetail{Err: errors.New(\"denied\")} }\nfunc file()(string,error){return \"\", err}\nfunc blind() CallDetail {return unreviewed()}"
	file, err := parser.ParseFile(token.NewFileSet(), "fixture.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, decl := range file.Decls {
		if got := unclassifiedReturns(decl.(*ast.FuncDecl), false); len(got) != 1 {
			t.Fatalf("missed undeclared exit in %s", decl.(*ast.FuncDecl).Name)
		}
	}
}

func unclassifiedReturns(fn *ast.FuncDecl, readForward bool) []token.Pos {
	var failures []token.Pos
	ast.Inspect(fn.Body, func(node ast.Node) bool {
		ret, ok := node.(*ast.ReturnStmt)
		if !ok {
			return true
		}
		if len(ret.Results) == 0 {
			failures = append(failures, ret.Pos())
			return true
		}
		if len(ret.Results) == 2 {
			if !declaredErrorExpr(ret.Results[1]) {
				failures = append(failures, ret.Pos())
			}
			return true
		}
		if len(ret.Results) == 1 {
			switch value := ret.Results[0].(type) {
			case *ast.CompositeLit:
				for _, element := range value.Elts {
					field, ok := element.(*ast.KeyValueExpr)
					if !ok {
						failures = append(failures, ret.Pos())
						continue
					}
					if key, ok := field.Key.(*ast.Ident); ok && key.Name == "Err" && !declaredErrorExpr(field.Value) {
						// The detailed read wrapper forwards ReadFile.Call's checked error.
						id, ok := field.Value.(*ast.Ident)
						if !readForward || !ok || id.Name != "err" {
							failures = append(failures, ret.Pos())
						}
					}
				}
			case *ast.CallExpr:
				switch failureExprName(value.Fun) {
				case "fail", "r.retained", "s.call", "s.callDirect", "t.call", "powerShellTextWriteNotice":
				default:
					failures = append(failures, ret.Pos())
				}
			default:
				failures = append(failures, ret.Pos())
			}
		}
		return true
	})
	return failures
}

func declaredErrorExpr(expr ast.Expr) bool {
	switch failureExprName(expr) {
	case "nil", "detail.Err":
		return true
	}
	call, ok := expr.(*ast.CallExpr)
	if !ok {
		return false
	}
	switch failureExprName(call.Fun) {
	case "failuref", "declareCause":
		return true
	case "fmt.Errorf":
		// edit_file preserves the typed cause when prepending its conflict note.
		format, ok := call.Args[0].(*ast.BasicLit)
		return ok && format.Value == "\"%serror: %w\"" && len(call.Args) == 3 && declaredErrorExpr(call.Args[2])
	}
	return false
}

func failureExprName(expr ast.Expr) string {
	switch n := expr.(type) {
	case *ast.Ident:
		return n.Name
	case *ast.SelectorExpr:
		return failureExprName(n.X) + "." + n.Sel.Name
	}
	return ""
}
