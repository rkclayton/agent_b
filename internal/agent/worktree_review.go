package agent

import (
	"context"
	"crypto/sha256"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"harness/internal/events"
	"harness/internal/session"
	"harness/internal/tools"
)

type worktreeScopeKey struct{}

type worktreeScope string

const (
	worktreeReview worktreeScope = "review"
	worktreeEdit   worktreeScope = "edit"
)

var readOnlyRequest = regexp.MustCompile(`(?i)\b(read.only|without (making )?changes|(?:do not|don't) (change|modify|edit|write))\b`)
var reviewRequest = regexp.MustCompile(`(?i)\b(review|audit|inspect|verify|verification)\b`)
var editRequest = regexp.MustCompile(`(?i)(?:^(?:please\s+)?|\b(?:and|then)\s+(?:please\s+)?)(?:fix|correct|repair|implement|edit|modify|change|update|apply|write|add|remove|refactor|restore)\b`)

func runWorktreeScope(ctx context.Context, chat *session.Session, messages []events.Message) worktreeScope {
	inherited, _ := ctx.Value(worktreeScopeKey{}).(worktreeScope)
	if inherited == worktreeReview || chat.Role == "e" {
		return inherited
	}
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role != "user" {
			continue
		}
		text := strings.TrimSpace(messages[i].Content)
		switch strings.ToLower(strings.TrimRight(text, ".!")) {
		case "go", "continue", "resume", "proceed", "retry":
			continue
		}
		if readOnlyRequest.MatchString(text) {
			return worktreeReview
		}
		if editRequest.MatchString(text) {
			return worktreeEdit
		}
		if reviewRequest.MatchString(text) {
			return worktreeReview
		}
		break
	}
	return inherited
}

const (
	worktreeReviewBlocked  = "error: protected worktree review requires read-only discovery or an isolated verification run"
	worktreeMutationDenied = "error: protected worktree change was not approved for this call"
)

func worktreeProtectionDenial(reason, message string) *tools.CallOutcome {
	log.Printf("worktree protection: step=dispatch class=policy reason=%s", reason)
	return &tools.CallOutcome{FailureClass: ClassDenied, Content: message}
}

func repositoryRoot(directory string) string {
	path, err := session.RealPath(directory)
	if err != nil {
		return ""
	}
	for depth := 0; depth < 64; depth++ {
		if marker, err := os.Lstat(filepath.Join(path, ".git")); err == nil && (marker.IsDir() || marker.Mode().IsRegular()) {
			return path
		}
		parent := filepath.Dir(path)
		if parent == path {
			break
		}
		path = parent
	}
	return ""
}

func toolWorktreeScope(ctx context.Context, chat *session.Session, args map[string]any) worktreeScope {
	scope, _ := ctx.Value(worktreeScopeKey{}).(worktreeScope)
	if scope == worktreeReview || args["intent"] != "verification" && args["intent"] != "inspection" {
		return scope
	}
	workspace, _ := chat.WorkspaceLocation()
	if repositoryRoot(workspace) != "" {
		return worktreeReview
	}
	return scope
}

// Only known Git built-ins are launched in a review. Arbitrary scripts are
// opaque: a different working directory alone does not contain their writes.
func (r *Runner) protectWorktree(ctx context.Context, chat *session.Session, runID, callID, name string, args map[string]any) (map[string]any, *reviewTargetStamp, *tools.CallOutcome) {
	if toolWorktreeScope(ctx, chat, args) != worktreeReview {
		return args, nil, nil
	}
	switch name {
	case "write_file", "edit_file", "run_script":
		return nil, nil, worktreeProtectionDenial("unconfined", worktreeReviewBlocked+". Use file reads or ask for a specific edit separately.")
	case "process":
		switch args["action"] {
		case "read", "list", "wait":
			return args, nil, nil
		case "start":
		default:
			return nil, nil, worktreeProtectionDenial("process_control", worktreeReviewBlocked+". Use Stop to cancel the run.")
		}
	case "shell":
	default:
		return args, nil, nil
	}

	git, ok := tools.InspectReviewGit(args)
	if !ok {
		return nil, nil, worktreeProtectionDenial("unconfined", worktreeReviewBlocked+". Use read_file, list_dir, search, or a read-only Git query. Run arbitrary tests only in an independently isolated copy.")
	}
	if !git.ChangesState {
		return git.DirectArguments(args), nil, nil
	}
	if chat.Role == "e" {
		return nil, nil, worktreeProtectionDenial("helper_write", worktreeMutationDenied+". Ask in the parent chat.")
	}
	if git.File == "" || name != "shell" {
		return nil, nil, worktreeProtectionDenial("shared_state", worktreeReviewBlocked+". "+git.Effect+". Use an isolated checkout for this operation.")
	}
	workspace, _ := chat.WorkspaceLocation()
	root := repositoryRoot(workspace)
	directory, err := session.RealPath(workspace)
	if root == "" || err != nil || args["working_directory"] != nil {
		return nil, nil, worktreeProtectionDenial("target", worktreeMutationDenied+". Open the intended worktree and request the operation there.")
	}
	stamp, checked := reviewFileStamp(root, directory, git.File)
	if !checked {
		return nil, nil, worktreeProtectionDenial("target", worktreeMutationDenied+". The file or index identity could not be verified.")
	}
	launch := git.DirectArguments(args)
	launch["working_directory"] = directory
	card := map[string]any{
		"worktree_mutation": true,
		"command":           git.Command(),
		"working_folder":    directory,
		"reason":            git.Effect,
	}
	approvalID := callID + ":" + runID + ":" + r.id("worktree")
	decision, err := r.gate.WaitBoundaryDecision(ctx, chat, runID, approvalID, "worktree.change", card)
	r.gate.noteWaited(chat.ID, callID, r.gate.takeWaited(chat.ID, approvalID))
	if err != nil || decision != "once" && decision != "approve" || ctx.Err() != nil {
		return nil, nil, worktreeProtectionDenial("consent", worktreeMutationDenied)
	}
	current, checked := reviewFileStamp(root, directory, git.File)
	if !checked || current != stamp || repositoryRoot(directory) != root {
		return nil, nil, worktreeProtectionDenial("target_changed", worktreeMutationDenied+". The worktree changed while approval was open.")
	}
	return launch, &stamp, nil
}

const reviewFileLimit = 64 << 20

type reviewTargetStamp struct {
	path, index         string
	fileHash, indexHash [sha256.Size]byte
}

func reviewFileStamp(root, directory, file string) (stamp reviewTargetStamp, ok bool) {
	target := filepath.Join(directory, filepath.FromSlash(file))
	actual, err := session.RealPath(target)
	if err != nil || !strings.EqualFold(actual, target) {
		return stamp, false
	}
	stamp.path = actual
	gitDir := filepath.Join(root, ".git")
	marker, err := os.Lstat(gitDir)
	if err != nil {
		return stamp, false
	}
	if !marker.IsDir() {
		if !marker.Mode().IsRegular() || marker.Size() > 4096 {
			return stamp, false
		}
		text, err := os.ReadFile(gitDir)
		location, found := strings.CutPrefix(strings.TrimSpace(string(text)), "gitdir: ")
		if err != nil || !found || location == "" {
			return stamp, false
		}
		gitDir = location
		if !filepath.IsAbs(gitDir) {
			gitDir = filepath.Join(root, gitDir)
		}
	}
	stamp.index, err = session.RealPath(filepath.Join(gitDir, "index"))
	if err != nil {
		return stamp, false
	}
	stamp.fileHash, ok = reviewFileHash(stamp.path)
	if !ok {
		return stamp, false
	}
	stamp.indexHash, ok = reviewFileHash(stamp.index)
	return stamp, ok
}

func reviewFileHash(path string) (sum [sha256.Size]byte, ok bool) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > reviewFileLimit {
		return sum, false
	}
	file, err := os.Open(path)
	if err != nil {
		return sum, false
	}
	defer file.Close()
	hasher := sha256.New()
	n, err := io.Copy(hasher, io.LimitReader(file, reviewFileLimit+1))
	if err != nil || n != info.Size() {
		return sum, false
	}
	copy(sum[:], hasher.Sum(nil))
	return sum, true
}

func (s reviewTargetStamp) stillCurrent() bool {
	hash, ok := reviewFileHash(s.path)
	if !ok || hash != s.fileHash {
		return false
	}
	index, ok := reviewFileHash(s.index)
	return ok && index == s.indexHash
}

func (s reviewTargetStamp) copyIndex() (string, bool) {
	original, err := os.Open(s.index)
	if err != nil {
		return "", false
	}
	defer original.Close()
	copyFile, err := os.CreateTemp("", "agentb-review-index-*")
	if err != nil {
		return "", false
	}
	path := copyFile.Name()
	hasher := sha256.New()
	n, err := io.Copy(io.MultiWriter(copyFile, hasher), io.LimitReader(original, reviewFileLimit+1))
	closeErr := copyFile.Close()
	if err != nil || closeErr != nil || n > reviewFileLimit || !slices.Equal(hasher.Sum(nil), s.indexHash[:]) {
		_ = os.Remove(path)
		return "", false
	}
	return path, true
}
