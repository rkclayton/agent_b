package agent

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"harness/internal/events"
)

const rulesBaseline = "<!-- inventory"

func TestRulesPageMatchesRuntime2vg(t *testing.T) {
	root := filepath.Join("..", "..")
	page := ruleRead(t, filepath.Join(root, "docs", "RULES.md"))
	stopRows, rows, problems := rulesPageCodes(page)
	for _, reason := range events.StopReasons {
		if !stopRows[reason] {
			problems = append(problems, "stop reason without a row: "+reason)
		}
	}
	for reason := range stopRows {
		if !events.DeclaredStopReason(reason) {
			problems = append(problems, "row names a stop reason nothing emits: "+reason)
		}
	}
	existing := outcomeInventory(page)
	scopes := map[string][]string{}
	for _, dir := range []string{"cmd", "internal", "pkg"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() {
				if entry.Name() == "testdata" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			name, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			name = filepath.ToSlash(name)
			scope := strings.Join(strings.Split(name, "/")[:2], "/")
			candidates, mismatch := outcomeSites(name, ruleRead(t, path), rows)
			scopes[scope] = append(scopes[scope], candidates...)
			problems = append(problems, mismatch...)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for scope, sites := range scopes {
		if len(sites) == 0 {
			continue
		}
		want := fmt.Sprintf("%d %x", len(sites), sha256.Sum256([]byte(strings.Join(sites, "\n"))))
		if existing[scope] != want {
			problems = append(problems, "review changed outcomes in "+scope+"; inventory "+scope+" "+want)
		}
		delete(existing, scope)
	}
	for scope := range existing {
		problems = append(problems, "inventory no longer covers live code: "+scope)
	}
	slices.Sort(problems)
	if len(problems) != 0 {
		t.Fatalf("rules page mismatch:\n%s", strings.Join(problems, "\n"))
	}
	t.Logf("rules page checks %d run endings and %d source scopes against %d registered rows", len(stopRows), len(scopes), len(rows))
}

func outcomeInventory(page string) map[string]string {
	_, section, _ := strings.Cut(page, rulesBaseline)
	entries := make(map[string]string)
	for _, line := range strings.Split(section, "\n") {
		if scope, value, ok := strings.Cut(strings.TrimSpace(line), " "); ok && strings.Contains(scope, "/") {
			fields := strings.Fields(value)
			if len(fields) == 2 && len(fields[1]) == 64 {
				entries[scope] = value
			}
		}
	}
	return entries
}

// Use the control flow and its outcomes, including alternate branches and
// result shaping. Messages and variable names do not decide whether to inspect a path.
// Existing sites are pinned by package. New calls that intentionally refuse or
// change a result may carry a registered row at the statement that owns the outcome.
func outcomeSites(path, source string, rows map[string]bool) ([]string, []string) {
	fileset := token.NewFileSet()
	file, err := parser.ParseFile(fileset, path, source, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return nil, []string{err.Error()}
	}
	annotations := map[int]string{}
	for _, group := range file.Comments {
		for _, comment := range group.List {
			if row, ok := strings.CutPrefix(comment.Text, "// rules: "); ok {
				annotations[fileset.Position(comment.Pos()).Line] = strings.TrimSpace(row)
			}
		}
	}

	printNode := func(node ast.Node) string {
		if node == nil {
			return ""
		}
		var body bytes.Buffer
		_ = format.Node(&body, token.NewFileSet(), node)
		return body.String()
	}
	var sites, problems []string
	ast.PreorderStack(file, nil, func(node ast.Node, stack []ast.Node) bool {
		switch node := node.(type) {
		case *ast.ReturnStmt, *ast.BranchStmt, *ast.SliceExpr, *ast.SendStmt:
		case *ast.ExprStmt:
			if call, ok := node.X.(*ast.CallExpr); !ok || !outcomeCall(call) {
				return true
			}
		case *ast.AssignStmt:
			if !outcomeAssignment(node) {
				return true
			}
		default:
			return true
		}
		pos := fileset.Position(node.Pos())
		row := annotations[pos.Line]
		if row == "" {
			row = annotations[pos.Line-1]
		}
		if row != "" {
			if !rows[row] {
				problems = append(problems, fmt.Sprintf("%s:%d: unknown Rules row %q", path, pos.Line, row))
			}
			return false
		}
		parts := []string{path}
		for i, parent := range stack {
			switch branch := parent.(type) {
			case *ast.FuncDecl:
				parts = append(parts, branch.Name.Name)
				if branch.Recv != nil {
					parts = append(parts, printNode(branch.Recv.List[0].Type))
				}
			case *ast.IfStmt:
				condition := printNode(branch.Init) + " " + printNode(branch.Cond)
				if i+1 < len(stack) && stack[i+1] == branch.Else || i+1 == len(stack) && node == branch.Else {
					condition = "else " + condition
				}
				parts = append(parts, condition)
			case *ast.CaseClause:
				for _, item := range branch.List {
					parts = append(parts, printNode(item))
				}
			case *ast.SwitchStmt:
				parts = append(parts, printNode(branch.Init), printNode(branch.Tag))
			case *ast.TypeSwitchStmt:
				parts = append(parts, printNode(branch.Init), printNode(branch.Assign))
			case *ast.ForStmt:
				parts = append(parts, printNode(branch.Init), printNode(branch.Cond), printNode(branch.Post))
			case *ast.RangeStmt:
				parts = append(parts, printNode(branch.X))
			case *ast.CommClause:
				parts = append(parts, printNode(branch.Comm))
			}
		}
		sites = append(sites, strings.Join(append(parts, printNode(node)), "|"))
		return false
	})
	return sites, problems
}

func outcomeCall(call *ast.CallExpr) bool {
	name := ""
	switch f := call.Fun.(type) {
	case *ast.Ident:
		name = f.Name
	case *ast.SelectorExpr:
		name = f.Sel.Name
	}
	switch name {
	case "Error", "Errorf", "Fail", "Fatal", "Fatalf", "Exit", "panic",
		"WriteHeader", "writeJSON", "writeError", "httpError", "badRequest", "method",
		"appProblem", "phoneProblem", "abort", "Abort", "Stop", "Finish", "finish",
		"emit", "Emit", "Publish", "publish", "stopRun", "setStopReason", "cancel":
		return true
	}
	return false
}

func outcomeAssignment(node *ast.AssignStmt) bool {
	for _, expression := range node.Lhs {
		var name string
		switch field := expression.(type) {
		case *ast.Ident:
			name = field.Name
		case *ast.SelectorExpr:
			name = field.Sel.Name
		}
		switch strings.ToLower(name) {
		case "content", "output", "reply", "result", "reason", "stopreason", "err", "status":
			return true
		}
	}
	return false
}

// rulesPageCodes reads every backticked code in the "You see" column: section 1's are stop
// reasons, the rest are refusal and result words. It also reports a heading row with no rows
// under it, a row outside a table, and a row missing its setting or its authority.
func rulesPageCodes(page string) (map[string]bool, map[string]bool, []string) {
	runEnds, codes, problems := map[string]bool{}, map[string]bool{}, []string{}
	code := regexp.MustCompile("`([^`]+)`")
	section, previous, heading := "", "", ""
	authority := regexp.MustCompile(`^(operator [0-9]{4}-[0-9]{2}-[0-9]{2}.*“.+”.*item .+|planner, item .+|not asked for; found [0-9]{4}-[0-9]{2}-[0-9]{2})$`)
	for _, line := range strings.Split(strings.ReplaceAll(page, "\r\n", "\n"), "\n") {
		if strings.HasPrefix(line, "## ") {
			section = line
		}
		if !strings.HasPrefix(line, "| ") {
			if heading != "" {
				problems = append(problems, "heading with no rows: "+heading)
			}
			previous, heading = line, ""
			continue
		}
		if !strings.HasPrefix(previous, "|") && !strings.HasPrefix(line, "| Rule | When |") {
			problems = append(problems, "row outside a table: "+line)
		}
		previous = line
		cells := strings.Split(strings.Trim(line, "| "), " | ")
		if len(cells) != 5 || cells[0] == "Rule" || strings.HasPrefix(cells[0], "---") {
			continue
		}
		if strings.HasPrefix(cells[0], "**") {
			if heading != "" {
				problems = append(problems, "heading with no rows: "+heading)
			}
			heading = cells[0]
			continue
		}
		heading = ""
		if strings.TrimSpace(cells[3]) == "" || !authority.MatchString(cells[4]) {
			problems = append(problems, "row without its setting or authority: "+cells[0])
		}
		codes[cells[0]] = true
		if strings.HasPrefix(section, "## 1 ") {
			for _, match := range code.FindAllStringSubmatch(cells[2], -1) {
				runEnds[match[1]] = true
			}
		}
	}
	return runEnds, codes, problems
}

func ruleRead(t *testing.T, path string) string {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}
