package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/session"
	"harness/internal/tools"
)

// helperFolderPattern finds the folder the helper was shown, in what its tools answered.
var helperFolderPattern = regexp.MustCompile(`[A-Za-z]:(?:\\\\|/)[^"\s]*?agentb-helper-[0-9]+|/[^"\s]*?agentb-helper-[0-9]+`)

// filesFixture: a writing helper that makes one file each by write_file, by run_script
// and by a command's redirect, then names the three paths it was shown in its answer.
// hold, when set, keeps the helper's second turn waiting until the context ends.
func filesFixture(t *testing.T, root string, names [3]string, hold bool) (*Runner, *session.Session) {
	t.Helper()
	var mu sync.Mutex
	turns := map[string]int{}
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		// one helper per first message; the stand-in tells helpers apart by their task
		key := "helper"
		if index := strings.Index(string(body), "task-"); index >= 0 {
			key = string(body[index : index+7])
		}
		mu.Lock()
		turns[key]++
		turn := turns[key]
		mu.Unlock()
		switch turn {
		case 1:
			script := "Set-Content -NoNewline -Path " + names[1] + " -Value 'from run_script'"
			redirect := "Set-Content -NoNewline -Path " + names[2] + " -Value 'from a redirect'; (Get-Location).Path"
			if runtime.GOOS != "windows" {
				script = "open('" + names[1] + "','w').write('from run_script')"
				redirect = "printf 'from a redirect' > " + names[2] + "; pwd"
			}
			language := "powershell"
			if runtime.GOOS != "windows" {
				language = "python"
			}
			scriptArgs, _ := json.Marshal(map[string]any{"language": language, "source": script})
			shellArgs, _ := json.Marshal(map[string]any{"command": redirect})
			list := []any{
				map[string]any{"index": 0, "id": "w", "type": "function", "function": map[string]any{"name": "write_file", "arguments": `{"path":"` + names[0] + `","content":"from write_file"}`}},
				map[string]any{"index": 1, "id": "s", "type": "function", "function": map[string]any{"name": "run_script", "arguments": string(scriptArgs)}},
				map[string]any{"index": 2, "id": "c", "type": "function", "function": map[string]any{"name": "shell", "arguments": string(shellArgs)}},
			}
			writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"tool_calls": list}, "finish_reason": "tool_calls"}}, "usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 4}})
		default:
			if hold {
				<-r.Context().Done()
				return
			}
			folder := strings.ReplaceAll(helperFolderPattern.FindString(string(body)), `\\`, `\`)
			var named []string
			for _, name := range names {
				named = append(named, filepath.Join(folder, name))
			}
			answer := "Wrote " + strings.Join(named, " and ") + "."
			writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": answer}, "finish_reason": "stop"}}, "usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 4}})
		}
	}))
	t.Cleanup(model.Close)
	cfg := config.Defaults(t.TempDir())
	cfg.Context.Accounting, cfg.Approval.Mode = "estimated", config.ApprovalModeBoundaryOnly
	connection := cfg.Connections[0]
	connection.ID, connection.BaseURL, connection.Model = "main", model.URL, "fake"
	connection.Capabilities.NCtx, connection.Capabilities.Streaming, connection.Capabilities.ToolCalls = 32768, true, true
	connection.Context.NCtx, connection.Context.ReserveOutput = 32768, 2048
	connection.MaxConcurrent = 4
	cfg.Connections = []config.Connection{connection}
	bus := events.NewBus()
	coordinator := tools.NewFileCoordinator(session.NewWorkspaceRegistry(), func(id string) string { return id }, bus)
	if runtime.GOOS != "windows" {
		cfg.Shell.Command = []string{"sh", "-c"} // the default names powershell
	}
	shell := tools.NewShell(cfg.Shell)
	runner := NewRunner(bus, tools.New(tools.NewReadFile(cfg.Tools.ReadFile), tools.NewWriteFile(coordinator), shell, tools.NewRunScript(shell)), &PromptRenderer{text: "system", delegate: "helper"}, func(id string) (*config.Connection, bool) { return &connection, id == connection.ID }, func() config.Config { return cfg })
	runner.SetDelegateFileCoordinator(coordinator)
	parent := &session.Session{ID: "chat", ConnectionID: "main", Workspace: root, Scratch: true, Runnable: true, Run: session.RunState{RunID: "run", Status: "running"},
		ToolsEnabled: map[string]bool{"read_file": true, "write_file": true, "shell": true, "run_script": true}, ToolCalls: map[string]int{}, LastSeen: map[string]time.Time{}, SchemaTokens: map[string]int{}, MarginalTokens: map[string]int{}}
	return runner, parent
}

var filesWant = map[string]string{"by-write-file.txt": "from write_file", "by-run-script.txt": "from run_script", "by-redirect.txt": "from a redirect"}

// statedPaths are the absolute paths the parent is given in the helper's result.
func statedPaths(evidence string) []string {
	var found []string
	for _, line := range strings.Split(evidence, "\n") {
		if strings.HasPrefix(line, "- ") {
			path := strings.TrimPrefix(line, "- ")
			if cut := strings.LastIndex(path, " ("); cut > 0 {
				path = path[:cut]
			}
			if filepath.IsAbs(path) {
				found = append(found, path)
			}
		}
	}
	return found
}

func listFolder(t *testing.T, root string) []string {
	var names []string
	_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			rel, _ := filepath.Rel(root, path)
			names = append(names, filepath.ToSlash(rel))
		}
		return nil
	})
	sort.Strings(names)
	return names
}

// Item 35c check 2: after a writing helper ends, the parent reads every file at exactly
// the path the result states, byte-identical to what the helper wrote; the helper's own
// words name the same paths, not the copy it worked in.
func TestTheParentReadsAHelpersFilesWhereItsResultSays35c(t *testing.T) {
	root := t.TempDir()
	runner, parent := filesFixture(t, root, [3]string{"by-write-file.txt", "by-run-script.txt", "by-redirect.txt"}, false)
	result, err := runner.runDelegate(context.Background(), parent, tools.DelegateRequest{Task: "task-01 write three files", Write: true})
	if err != nil {
		t.Fatal(err)
	}
	evidence := result.Evidence()
	t.Logf("result:\n%s", evidence)
	t.Logf("the chat's folder after the helper: %v", listFolder(t, root))
	stated := statedPaths(evidence)
	if len(stated) != 3 {
		t.Fatalf("the result states %d file paths, want 3:\n%s", len(stated), evidence)
	}
	for _, path := range stated {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("the parent cannot read %s: %v", path, err)
		}
		if want := filesWant[filepath.Base(path)]; string(data) != want {
			t.Fatalf("%s holds %q, want %q", path, data, want)
		}
		if !strings.Contains(result.Summary, path) {
			t.Fatalf("the helper's words do not name %s:\n%s", path, result.Summary)
		}
	}
	if strings.Contains(evidence, "agentb-helper-") {
		t.Fatalf("the result still names the helper's copy:\n%s", evidence)
	}
}

// Item 35c check 3: two helpers at once write a file of the same name; both files survive
// under distinct names, and each result states where its own is.
func TestTwoHelpersWritingOneNameBothSurvive35c(t *testing.T) {
	root := t.TempDir()
	runner, parent := filesFixture(t, root, [3]string{"same.txt", "same-script.txt", "same-redirect.txt"}, false)
	results := make([]tools.DelegateResult, 2)
	var wait sync.WaitGroup
	for index := range 2 {
		wait.Add(1)
		go func() {
			defer wait.Done()
			result, err := runner.runDelegate(context.Background(), parent, tools.DelegateRequest{Task: fmt.Sprintf("task-%02d write", index+1), Write: true})
			if err != nil {
				t.Error(err)
			}
			results[index] = result
		}()
	}
	wait.Wait()
	seen := map[string]bool{}
	for _, result := range results {
		stated := statedPaths(result.Evidence())
		if len(stated) != 3 {
			t.Fatalf("result states %v:\n%s", stated, result.Evidence())
		}
		for _, path := range stated {
			if seen[path] {
				t.Fatalf("both helpers state %s", path)
			}
			seen[path] = true
			if data, err := os.ReadFile(path); err != nil || string(data) != filesWant[map[string]string{"same.txt": "by-write-file.txt", "same-script.txt": "by-run-script.txt", "same-redirect.txt": "by-redirect.txt"}[filepath.Base(path)]] {
				t.Fatalf("%s: %q %v", path, data, err)
			}
		}
	}
	t.Logf("the chat's folder after both helpers: %v", listFolder(t, root))
}

// Item 35c check 4: a helper stopped after its files were written leaves them, and the
// result says which and where.
func TestAStoppedHelperLeavesItsFiles35c(t *testing.T) {
	root := t.TempDir()
	runner, parent := filesFixture(t, root, [3]string{"by-write-file.txt", "by-run-script.txt", "by-redirect.txt"}, true)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	go func() {
		// stop once the three files exist in the helper's folder
		for ctx.Err() == nil {
			matches, _ := filepath.Glob(filepath.Join(os.TempDir(), "agentb-helper-*", "by-redirect.txt"))
			if len(matches) > 0 {
				time.Sleep(200 * time.Millisecond)
				cancel()
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
	}()
	result, err := runner.runDelegate(ctx, parent, tools.DelegateRequest{Task: "task-01 write three files", Write: true})
	if err == nil || result.Outcome != tools.DelegateCancelled {
		t.Fatalf("outcome %q err %v", result.Outcome, err)
	}
	evidence := result.Evidence()
	t.Logf("result:\n%s", evidence)
	stated := statedPaths(evidence)
	if len(stated) != 3 {
		t.Fatalf("the stopped helper's result states %v", stated)
	}
	for _, path := range stated {
		if data, err := os.ReadFile(path); err != nil || string(data) != filesWant[filepath.Base(path)] {
			t.Fatalf("%s: %q %v", path, data, err)
		}
	}
}
