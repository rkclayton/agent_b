package agent

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"harness/internal/events"
)

// refusalMarker finds the string literals that refuse a call (item 30s). Every one must carry
// a code from a row on docs/RULES.md, or be named in notARule with why it is not a rule.
var refusalMarker = regexp.MustCompile(`(?i)refus|denied|not allowed|blocked by|cannot be replaced|only to https|rule: |_domains`)

// notARule: marker literals that are words detected or classified, never a rule of Agent_b's.
var notARule = map[string]string{
	"denied": "error class word", "refus": "error words detected", "refusal": "a reason word for a detected error",
	"connection refused": "network error words", "access is denied": "OS words detected", "permission denied": "OS words detected",
	"is denied": "OS words detected", "Permission denied (": "SSH words detected", "the server refused the key": "a server's refusal, reported",
	"the server refused the description: %s":                                      "a server's refusal, reported",
	"%s operator-identity override denied: session=%s call=%s command=%q path=%q": "log line",
}

// These runtime messages do not match the general refusal marker.
var additionalRules = []string{
	"path is outside the folder", "command was not started", "takes no parameter",
	"output bytes omitted at the 1 MiB capture bound", "source_truncated: ", "error: service identity not set up",
}

// outsideCode: codes on the page raised by a dependency, with the file that must still use it.
var outsideCode = map[string][2]string{"pin verification failed for": {"internal/tools/fetch.go", "github.com/Noooste/azuretls-client"}}

func TestRulesPageMatchesRuntime2vg(t *testing.T) {
	root := filepath.Join("..", "..")
	page := ruleRead(t, filepath.Join(root, "docs", "RULES.md"))
	runEnds, codes, problems := rulesPageCodes(page)
	paths := []string{filepath.Join(root, "cmd", "harness", "startup_services.go"), filepath.Join(root, "internal", "context", "one_rule.go"), filepath.Join(root, "internal", "context", "prune_order.go"), filepath.Join(root, "internal", "context", "compact.go"), filepath.Join(root, "internal", "web", "skills.go"), filepath.Join(root, "cmd", "agentb", "main.go")}
	paths = append(paths, filepath.Join(root, "internal", "web", "phone_access.go"), filepath.Join(root, "internal", "web", "phone_access_files.go"))
	paths = append(paths, filepath.Join(root, "internal", "web", "measure.go")) // item 356: Evaluate's requests and values
	for _, dir := range []string{"agent", "tools", "credential"} {
		entries, err := os.ReadDir(filepath.Join(root, "internal", dir))
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			if strings.HasSuffix(entry.Name(), ".go") && !strings.HasSuffix(entry.Name(), "_test.go") && entry.Name() != "error_class.go" {
				paths = append(paths, filepath.Join(root, "internal", dir, entry.Name()))
			}
		}
	}
	literal := regexp.MustCompile("\"(?:[^\"\\\\\\n]|\\\\.)*\"|`[^`]*`")
	values, exact, markers := []string{}, map[string]string{}, map[string]string{}
	for _, path := range paths {
		slash := filepath.ToSlash(path)
		for _, raw := range literal.FindAllString(ruleRead(t, path), -1) {
			value, err := strconv.Unquote(raw)
			if err != nil {
				continue
			}
			values = append(values, value)
			switch {
			case strings.Contains(slash, "/web/phone_access") && strings.HasPrefix(value, "phone_") && value != "phone_access":
				exact[value] = "scoped phone refusal"
			case strings.Contains(slash, "/tools/") && strings.HasPrefix(value, "error: "):
				exact[value] = "call refusal"
			case strings.Contains(value, "[tool result cut") || strings.Contains(value, "result removed at compaction") || strings.HasPrefix(value, "engines_benched:") || strings.HasPrefix(value, "[elided:"):
				exact[strings.TrimSpace(value)] = "result change"
			}
			if refusalMarker.MatchString(value) && len(value) < 400 {
				markers[value] = slash
			}
		}
	}
	// Run ends: the page's codes in section 1 are exactly the declared stop reasons.
	for _, reason := range events.StopReasons {
		if !runEnds[reason] {
			problems = append(problems, "stop reason without a row: "+reason)
		}
	}
	for reason := range runEnds {
		if !events.DeclaredStopReason(reason) {
			problems = append(problems, "row names a stop reason nothing emits: "+reason)
		}
	}
	// Refusals and changed results the old check knew by their exact words.
	for value, kind := range exact {
		if !codes[value] {
			problems = append(problems, kind+" without a row: "+strconv.Quote(value))
		}
	}
	for _, code := range additionalRules {
		if !codes[code] {
			problems = append(problems, "rule without a row: "+strconv.Quote(code))
		}
	}
	// Every refusal-shaped literal carries a code from a row.
	for value, path := range markers {
		if _, ok := notARule[value]; ok {
			continue
		}
		covered := false
		for code := range codes {
			if code != "error: " && len(code) >= 8 && strings.Contains(value, code) {
				covered = true
				break
			}
		}
		if !covered && !strings.HasPrefix(value, "Replace one unique old_string") {
			problems = append(problems, "refusal without a row: "+strconv.Quote(value)+" in "+path)
		}
	}
	// Every code on the page names something that exists.
	for code := range codes {
		if outside, ok := outsideCode[code]; ok {
			if !strings.Contains(ruleRead(t, filepath.Join(root, outside[0])), outside[1]) {
				problems = append(problems, "row names a dependency no longer used: "+code)
			}
			continue
		}
		found := false
		for _, value := range values {
			if strings.Contains(value, code) {
				found = true
				break
			}
		}
		if !found {
			problems = append(problems, "row names words nothing in the code says: "+strconv.Quote(code))
		}
	}
	for value := range notARule {
		if _, ok := markers[value]; !ok {
			problems = append(problems, "notARule names a literal that no longer exists: "+strconv.Quote(value))
		}
	}
	sort.Strings(problems)
	if len(problems) > 0 {
		t.Fatalf("rules page mismatch:\n%s", strings.Join(problems, "\n"))
	}
	t.Logf("rules page matches %d run ends, %d exact refusals and result changes, %d refusal literals, %d codes on the page", len(runEnds), len(exact), len(markers), len(codes))
}

// rulesPageCodes reads every backticked code in the "You see" column: section 1's are stop
// reasons, the rest are refusal and result words. It also reports a heading row with no rows
// under it, a row outside a table, and a row missing its setting or its authority.
func rulesPageCodes(page string) (map[string]bool, map[string]bool, []string) {
	runEnds, codes, problems := map[string]bool{}, map[string]bool{}, []string{}
	code := regexp.MustCompile("`([^`]+)`")
	section, previous, heading := "", "", ""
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
		if strings.TrimSpace(cells[3]) == "" || strings.TrimSpace(cells[4]) == "" {
			problems = append(problems, "row without its setting or authority: "+cells[0])
		}
		for _, match := range code.FindAllStringSubmatch(cells[2], -1) {
			if strings.HasPrefix(section, "## 1 ") {
				runEnds[match[1]] = true
			} else {
				codes[match[1]] = true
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
