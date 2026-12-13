package tools

import (
	"context"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"time"

	"harness/internal/quietproc"
)

type reviewRestoreKey struct{}

type reviewRestore struct {
	index   string
	current func() bool
}

func WithReviewRestore(ctx context.Context, index string, current func() bool) context.Context {
	return context.WithValue(ctx, reviewRestoreKey{}, reviewRestore{index: index, current: current})
}

func reviewRestoreHasNoFilters(ctx context.Context, launch *directLaunch) bool {
	check, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	for _, cached := range []bool{false, true} {
		args := []string{"--no-pager", "--no-optional-locks", "check-attr", "-z"}
		if cached {
			args = append(args, "--cached")
		}
		args = append(args, "filter", "--", launch.arguments[len(launch.arguments)-1])
		cmd := quietproc.Quiet(exec.CommandContext(check, launch.resolved, args...))
		cmd.Dir = launch.directory
		cmd.Env = childCommandEnvironment(os.Environ(), map[string]string{"GIT_ALLOW_PROTOCOL": "", "GIT_NO_LAZY_FETCH": "1"})
		out, err := cmd.Output()
		fields := strings.Split(string(out), "\x00")
		if err != nil || len(fields) != 4 || fields[1] != "filter" || fields[2] != "unspecified" && fields[2] != "unset" {
			return false
		}
	}
	return true
}

type ReviewGit struct {
	arguments    []string
	ChangesState bool
	Effect       string
	File         string
}

var reviewGitWord = regexp.MustCompile(`^[a-zA-Z0-9_.:/=+@~-]+$`)
var reviewGitOptions = []string{"--no-pager", "--no-optional-locks", "--literal-pathspecs", "-c", "core.fsmonitor=false",
	"-c", "core.hooksPath=/dev/null", "-c", "core.splitIndex=false"}

// InspectReviewGit accepts literal argv or a simple one-line Git invocation.
// It never forwards a shell expression, a model-provided program path or
// configuration override into a protected review.
func InspectReviewGit(args map[string]any) (ReviewGit, bool) {
	if args["environment"] != nil || args["ssh_login"] != nil || args["deliverables"] != nil {
		return ReviewGit{}, false
	}
	var words []string
	if executable, ok := args["executable"].(string); ok {
		if args["command"] != nil {
			return ReviewGit{}, false
		}
		words = append(words, executable)
		switch values := args["arguments"].(type) {
		case []any:
			for _, value := range values {
				word, ok := value.(string)
				if !ok {
					return ReviewGit{}, false
				}
				words = append(words, word)
			}
		case nil:
		default:
			return ReviewGit{}, false
		}
	} else {
		command, _ := args["command"].(string)
		if strings.ContainsAny(command, "\r\n") || args["working_directory"] != nil {
			return ReviewGit{}, false
		}
		words = strings.Fields(command)
	}
	if len(words) < 2 || len(words) > 32 || !slices.Contains([]string{"git", "git.exe"}, strings.ToLower(words[0])) {
		return ReviewGit{}, false
	}
	for _, word := range words[1:] {
		if len(word) > 512 || !reviewGitWord.MatchString(word) {
			return ReviewGit{}, false
		}
	}
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(strings.ToUpper(name), "GIT_") {
			switch strings.ToUpper(name) {
			case "GIT_TERMINAL_PROMPT", "GIT_OPTIONAL_LOCKS", "GIT_PAGER":
			default:
				return ReviewGit{}, false
			}
		}
	}

	request := ReviewGit{arguments: words[1:]}
	if readOnlyReviewGit(request.arguments) {
		return request, true
	}
	request.Effect = reviewGitMutation(request.arguments)
	request.ChangesState = request.Effect != ""
	if (words[1] == "restore" || words[1] == "checkout") && request.ChangesState {
		request.File = words[len(words)-1]
	}
	return request, request.ChangesState
}

func readOnlyReviewGit(words []string) bool {
	options := words[1:]
	switch words[0] {
	case "rev-parse":
		return len(options) == 1 && slices.Contains([]string{"HEAD", "--show-toplevel", "--git-dir", "--show-prefix", "--is-inside-work-tree"}, options[0])
	case "ls-files":
		for _, option := range options {
			if !slices.Contains([]string{"--cached", "--stage", "--others", "--exclude-standard", "--full-name", "-z"}, option) {
				return false
			}
		}
		return true
	case "branch":
		return slices.Equal(options, []string{"--show-current"})
	case "show-ref":
		return len(options) == 0 || slices.Equal(options, []string{"--head"})
	case "worktree":
		return slices.Equal(options, []string{"list"}) || slices.Equal(options, []string{"list", "--porcelain"})
	case "remote":
		return len(options) == 0 || slices.Equal(options, []string{"-v"})
	default:
		return false
	}
}

func reviewGitMutation(words []string) string {
	switch {
	case slices.Equal(words, []string{"stash", "push"}), slices.Equal(words, []string{"stash", "push", "-u"}), slices.Equal(words, []string{"stash", "push", "--include-untracked"}):
		return "Git stash push removes staged and working changes from this checkout into a new stash. The untracked option also removes untracked files"
	case slices.Equal(words, []string{"stash", "pop"}), slices.Equal(words, []string{"stash", "pop", "--index"}):
		return "Git stash pop applies the current top stash to this checkout and removes it on success. The index option also reapplies staged changes"
	case slices.Equal(words, []string{"reset", "--hard", "HEAD"}):
		return "Git reset discards staged and unstaged tracked changes in this checkout"
	case slices.Equal(words, []string{"clean", "-fd"}), slices.Equal(words, []string{"clean", "-f", "-d"}):
		return "Git clean deletes untracked files and directories in this checkout"
	case len(words) == 3 && (words[0] == "restore" || words[0] == "checkout") && words[1] == "--" && simpleReviewFile(words[2]):
		return "This replaces the named file with its indexed contents and discards unstaged changes to that file"
	default:
		return ""
	}
}

func simpleReviewFile(value string) bool {
	if strings.HasPrefix(value, "/") || strings.Contains(value, ":") || value == "" {
		return false
	}
	for _, part := range strings.Split(value, "/") {
		if part == "." || part == ".." || strings.EqualFold(part, ".git") || part == "" {
			return false
		}
	}
	return true
}

func (g ReviewGit) Command() string { return "git " + strings.Join(g.arguments, " ") }

func (g ReviewGit) DirectArguments(original map[string]any) map[string]any {
	argv := make([]any, 0, len(reviewGitOptions)+len(g.arguments))
	for _, argument := range reviewGitOptions {
		argv = append(argv, argument)
	}
	for _, argument := range g.arguments {
		argv = append(argv, argument)
	}
	args := map[string]any{"executable": "git", "arguments": argv}
	for _, key := range []string{"action", "working_directory", "timeout_s", "run_timeout_s", "intent"} {
		if value, present := original[key]; present {
			args[key] = value
		}
	}
	return args
}
