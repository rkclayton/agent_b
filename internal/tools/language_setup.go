package tools

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"harness/internal/quietproc"
	"harness/internal/session"
)

type codeServerRecipe struct {
	executable, nodeEntry string
	packages              []string
}

var codeServerRecipes = map[string]codeServerRecipe{
	"python":     {executable: "pyright-langserver", nodeEntry: "pyright/langserver.index.js", packages: []string{"pyright@1.1.414"}},
	"typescript": {executable: "typescript-language-server", nodeEntry: "typescript-language-server/lib/cli.mjs", packages: []string{"typescript-language-server@6.1.0", "typescript@5.9.3"}},
	"go":         {executable: "gopls", packages: []string{"golang.org/x/tools/gopls@v0.20.0"}},
}

type LanguageSetupRow struct {
	Language   string   `json:"language"`
	Extension  string   `json:"extension"`
	Project    string   `json:"project"`
	Command    []string `json:"command"`
	State      string   `json:"state"`
	Detail     string   `json:"detail,omitempty"`
	Identity   string   `json:"identity"`
	CanInstall bool     `json:"can_install"`
	file       string
	key        string
}

type codeSetupWork struct {
	state, detail string
	started       time.Time
}

type LanguageSetup struct {
	manager   *languageDiagnostics
	mu        sync.Mutex
	jobs      map[string]codeSetupWork
	running   map[string]bool
	discovery map[string]codeSetupDiscovery
}

type codeSetupDiscovery struct {
	files map[string]string
	until time.Time
}

func NewLanguageSetup(manager *languageDiagnostics, application string) *LanguageSetup {
	manager.managedRoot = filepath.Join(application, "language-servers")
	return &LanguageSetup{manager: manager, jobs: make(map[string]codeSetupWork), running: make(map[string]bool), discovery: make(map[string]codeSetupDiscovery)}
}

func (s *LanguageSetup) discover(ctx context.Context, code *Code, root string) map[string]string {
	now := time.Now()
	s.mu.Lock()
	cached := s.discovery[root]
	s.mu.Unlock()
	if now.Before(cached.until) {
		return cached.files
	}
	paths, _ := code.sourceFiles(ctx, root, codeScanEntries)
	files := map[string]string{}
	for _, path := range paths {
		language := codeLanguage(filepath.Ext(path))
		if files[language] == "" {
			files[language] = path
		}
	}
	for language, markers := range codeMarkers {
		if files[language] == "" && hasCodeMarker(root, markers) {
			files[language] = filepath.Join(root, "source"+codeExtensions[language][0])
		}
	}
	s.mu.Lock()
	if len(s.discovery) >= 16 {
		var oldest string
		for prior, entry := range s.discovery {
			if oldest == "" || entry.until.Before(s.discovery[oldest].until) {
				oldest = prior
			}
		}
		delete(s.discovery, oldest)
	}
	s.discovery[root] = codeSetupDiscovery{files: files, until: now.Add(15 * time.Second)}
	s.mu.Unlock()
	return files
}

func (s *LanguageSetup) Rows(ctx context.Context, chat *session.Session) ([]LanguageSetupRow, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	code := NewCode(s.manager)
	root, _, err := code.project(ctx, chat, "")
	if err != nil {
		return nil, err
	}
	if filepath.Dir(root) == root {
		return nil, errors.New("choose a project folder")
	}
	// The displayed command is the exact per-file configuration, including
	// a JavaScript-specific override in a mixed TypeScript/JavaScript folder.
	posture := s.manager.posture(ctx)
	files := s.discover(ctx, code, root)
	rows := make([]LanguageSetupRow, 0, len(files))
	for language, file := range files {
		project := root
		if chosen, _, error := code.project(ctx, chat, file); error == nil {
			project = chosen
		}
		extension := strings.ToLower(filepath.Ext(file))
		command := s.manager.configured(extension)
		identity := "you"
		if posture.active {
			identity = "service account"
		}
		row := LanguageSetupRow{Language: language, Extension: extension, Project: project, Command: command, State: "found", Identity: identity, file: file}
		row.key = strings.Join([]string{project, posture.key(), language, strings.Join(command, "\x00")}, "\x00")
		if err := s.resolveForStatus(posture, row); err != nil {
			row.State = "missing"
			if recipe, ok := codeServerRecipes[language]; ok && len(command) > 0 && command[0] == recipe.executable {
				row.CanInstall = true
				if _, _, err := s.installCommand(language); err != nil {
					row.State, row.Detail = "missing_prerequisite", err.Error()
				}
			}
			if len(command) == 0 {
				row.Detail = "Set a language server executable first"
			}
		}
		s.mu.Lock()
		if job, ok := s.jobs[row.key]; ok {
			if job.state != "ready" || row.State == "found" {
				row.State, row.Detail = job.state, job.detail
			}
			if job.state == "install_failed" {
				row.CanInstall = true
			}
		}
		s.mu.Unlock()
		rows = append(rows, row)
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Language < rows[j].Language })
	return rows, nil
}

func (s *LanguageSetup) resolveForStatus(posture lspPosture, row LanguageSetupRow) error {
	check := func() (string, error) {
		_, _, _, err := s.manager.resolveCommand(posture, row.Project, row.file, row.Command)
		return "", err
	}
	if !posture.active {
		_, err := check()
		return err
	}
	if s.manager.shell.credential == nil {
		return errors.New("service account credential is unavailable")
	}
	password, err := s.manager.shell.credential.Read()
	if err != nil {
		return err
	}
	defer clearBytes(password)
	_, err = runAsServiceFileIdentity(posture.service, password, check)
	return err
}

func (s *LanguageSetup) Start(ctx context.Context, chat *session.Session, language, action string) error {
	rows, err := s.Rows(ctx, chat)
	if err != nil {
		return err
	}
	var chosen LanguageSetupRow
	for _, row := range rows {
		if row.Language == language {
			chosen = row
			break
		}
	}
	if chosen.key == "" {
		return errors.New("this language was not found in the project")
	}
	if action != "install" && action != "verify" {
		return errors.New("choose Install or Recheck")
	}
	s.mu.Lock()
	if s.running[chosen.key] || s.running[language] {
		s.mu.Unlock()
		return nil
	}
	if action == "install" && (!chosen.CanInstall || chosen.State == "missing_prerequisite") {
		s.mu.Unlock()
		return errors.New("the configured executable has no available installation recipe")
	}
	if len(s.jobs) >= 48 {
		var oldest string
		for key, job := range s.jobs {
			if !s.running[key] && (oldest == "" || job.started.Before(s.jobs[oldest].started)) {
				oldest = key
			}
		}
		if oldest == "" {
			s.mu.Unlock()
			return errors.New("language server setup is busy")
		}
		delete(s.jobs, oldest)
	}
	state := "checking"
	if action == "install" {
		state = "installing"
		s.running[language] = true
	}
	s.running[chosen.key] = true
	s.jobs[chosen.key] = codeSetupWork{state: state, started: time.Now()}
	s.mu.Unlock()
	posture := s.manager.posture(ctx)
	go s.run(chosen, posture, action)
	return nil
}

func (s *LanguageSetup) run(row LanguageSetupRow, posture lspPosture, action string) {
	defer func() {
		s.mu.Lock()
		delete(s.running, row.key)
		if action == "install" {
			delete(s.running, row.Language)
		}
		s.mu.Unlock()
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()
	go func() {
		select {
		case <-s.manager.done:
			cancel()
		case <-ctx.Done():
		}
	}()
	if action == "install" {
		if err := s.install(ctx, row.Language); err != nil {
			s.finish(row.key, "install_failed", "Install did not finish · "+err.Error())
			return
		}
		s.finish(row.key, "checking", "")
	}
	if err := s.verify(ctx, row, posture); err != nil {
		s.finish(row.key, "verification_failed", err.Error())
		return
	}
	s.finish(row.key, "ready", "")
}

func (s *LanguageSetup) finish(key, state, detail string) {
	s.mu.Lock()
	s.jobs[key] = codeSetupWork{state: state, detail: detail, started: time.Now()}
	s.mu.Unlock()
}

func (s *LanguageSetup) installCommand(language string) (string, []string, error) {
	recipe, ok := codeServerRecipes[language]
	if !ok {
		return "", nil, errors.New("set an existing server executable")
	}
	if recipe.nodeEntry == "" {
		goexe, err := exec.LookPath("go")
		if err != nil {
			return "", nil, errors.New("Install Go 1.24 or later, then recheck")
		}
		return goexe, append([]string{"install"}, recipe.packages...), nil
	}
	node, err := exec.LookPath("node")
	if err != nil {
		return "", nil, errors.New("Install Node.js and npm, then recheck")
	}
	args := []string{"install", "--no-audit", "--no-fund", "--ignore-scripts", "--no-save"}
	if runtime.GOOS != "windows" {
		npm, err := exec.LookPath("npm")
		if err != nil {
			return "", nil, errors.New("Install npm, then recheck")
		}
		return npm, append(args, recipe.packages...), nil
	}
	npmCLI := filepath.Join(filepath.Dir(node), "node_modules", "npm", "bin", "npm-cli.js")
	if _, err := os.Stat(npmCLI); err != nil {
		return "", nil, errors.New("Install npm beside Node.js, then recheck")
	}
	return node, append(append([]string{npmCLI}, args...), recipe.packages...), nil
}

func (s *LanguageSetup) install(ctx context.Context, language string) error {
	executable, args, err := s.installCommand(language)
	if err != nil {
		return err
	}
	dir := filepath.Join(s.manager.managedRoot, language)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return errors.New("cannot write the application’s language-server folder")
	}
	cmd := quietproc.Quiet(exec.CommandContext(ctx, executable, args...))
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "NPM_CONFIG_REGISTRY=https://registry.npmjs.org/", "NPM_CONFIG_IGNORE_SCRIPTS=true", "GOBIN="+dir, "GOWORK=off", "GOENV=off", "GOTOOLCHAIN=local", "GOTELEMETRY=off")
	if codeServerRecipes[language].nodeEntry != "" {
		cmd.Args = append(cmd.Args, "--prefix", dir)
	}
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return errors.New("installation timed out")
		}
		if exit, ok := err.(*exec.ExitError); ok {
			return fmt.Errorf("package manager exit %d", exit.ExitCode())
		}
		return errors.New("could not start the package manager")
	}
	return nil
}

func (s *LanguageSetup) verify(ctx context.Context, row LanguageSetupRow, posture lspPosture) error {
	mode := "bound"
	if posture.active {
		mode = "service"
	}
	ctx = withLSPIdentity(ctx, mode, row.Project)
	_, status := s.manager.withServer(ctx, row.Project, row.file, func(_ context.Context, server *languageServer) lspQueryStatus {
		if !server.supports("textDocument/definition") {
			return lspQueryUnsupported
		}
		return lspQueryOK
	})
	if status != lspQueryOK {
		return errors.New("Could not initialize definition lookup for " + row.Identity)
	}
	fixtureRoot, err := os.MkdirTemp(row.Project, ".agentb-language-check-")
	if err != nil {
		return errors.New("Could not create the semantic verification fixture")
	}
	defer func() {
		if real, err := session.RealPath(fixtureRoot); err == nil && session.SamePath(real, fixtureRoot) && within(row.Project, real) {
			_ = os.RemoveAll(real)
		}
	}()
	file, target, position, err := writeLanguageFixture(fixtureRoot, row.Language, row.Extension)
	if err != nil {
		return err
	}
	result := s.manager.query(ctx, fixtureRoot, file, "textDocument/definition", map[string]any{"textDocument": map[string]string{"uri": fileURI(file)}}, &position)
	s.manager.retireRoot(fixtureRoot)
	if result.status == lspQueryOK {
		locations, err := decodeCodeLocations(result.data)
		if err == nil {
			for _, location := range locations {
				if real := codeResultPath(fixtureRoot, location.URI); real != "" && session.SamePath(real, target) {
					return nil
				}
			}
		}
	}
	return errors.New("Server started but did not resolve the verification declaration")
}

func writeLanguageFixture(root, language, extension string) (file, target string, position codePosition, err error) {
	var files map[string]string
	var use, decl string
	switch language {
	case "python":
		use, decl = "use.py", "decl.py"
		files = map[string]string{"pyrightconfig.json": "{}",
			use: "from decl import fixture_value\nprint(fixture_value())\n", decl: "def fixture_value():\n    return 1\n"}
		position = codePosition{Line: 2, Character: 7}
	case "typescript":
		use, decl = "use"+extension, "decl"+extension
		files = map[string]string{"tsconfig.json": `{"compilerOptions":{"allowJs":true,"checkJs":true,"module":"commonjs","moduleResolution":"node"}}`,
			use: "import { fixtureValue } from './decl';\nfixtureValue();\n", decl: "export function fixtureValue() { return 1; }\n"}
		position = codePosition{Line: 2, Character: 1}
	case "go":
		use, decl = "use.go", "decl.go"
		files = map[string]string{"go.mod": "module example.test/fixture\n\ngo 1.24\n",
			use: "package fixture\nfunc useValue() { fixtureValue() }\n", decl: "package fixture\nfunc fixtureValue() int { return 1 }\n"}
		position = codePosition{Line: 2, Character: 19}
	default:
		return "", "", position, errors.New("No built-in semantic verification fixture for this language")
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o600); err != nil {
			return "", "", position, errors.New("Could not write the semantic verification fixture")
		}
	}
	return filepath.Join(root, use), filepath.Join(root, decl), position, nil
}
