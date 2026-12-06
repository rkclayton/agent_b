package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"harness/internal/config"
)

func TestRealCodeServers(t *testing.T) {
	servers := os.Getenv("AGENTB_TEST_LANGUAGE_SERVERS")
	if servers == "" {
		t.Skip("set AGENTB_TEST_LANGUAGE_SERVERS to the isolated language-server installation")
	}
	gopls := filepath.Join(servers, "bin", "gopls")
	if os.PathSeparator != '/' {
		gopls += ".exe"
	}
	for _, fixture := range []struct {
		language, ext, name string
		command             []string
	}{
		{"python", ".py", "fixture_value", []string{"node", filepath.Join(servers, "node_modules", "pyright", "langserver.index.js"), "--stdio"}},
		{"typescript", ".ts", "fixtureValue", []string{"node", filepath.Join(servers, "node_modules", "typescript-language-server", "lib", "cli.mjs"), "--stdio"}},
		{"go", ".go", "fixtureValue", []string{gopls}},
	} {
		t.Run(fixture.language, func(t *testing.T) {
			root := t.TempDir()
			file, target, position, err := writeLanguageFixture(root, fixture.language, fixture.ext)
			if err != nil {
				t.Fatal(err)
			}
			shadow := filepath.Join(root, "shadow"+fixture.ext)
			body := "def fixture_value(): return 2\n"
			if fixture.language == "typescript" {
				body = "export function fixtureValue() { return 2; }\n"
			}
			if fixture.language == "go" {
				if err := os.Mkdir(filepath.Join(root, "shadow"), 0o700); err != nil {
					t.Fatal(err)
				}
				shadow = filepath.Join(root, "shadow", "shadow.go")
				body = "package shadow\nfunc fixtureValue() int { return 2 }\n"
			}
			if err := os.WriteFile(shadow, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			cfg := config.Defaults(root)
			cfg.Tools.Diagnostics = map[string][]string{fixture.ext: fixture.command}
			manager := NewLanguageDiagnostics(NewShell(cfg.Shell), cfg.Tools.Diagnostics)
			defer manager.Close()
			identity := NewFileIdentity(nil)
			registry := New(identity.Wrap(NewCode(manager)))
			registry.Configure(cfg)
			chat := testSession(root, "code-real", "Fixture")
			chat.ToolsEnabled["code"] = true
			call := func(action, path string, line, column int) (string, time.Duration) {
				t.Helper()
				args := map[string]any{"action": action, "path": path, "name": fixture.name}
				if column > 0 {
					args["line"], args["column"] = float64(line), float64(column)
				}
				start := time.Now()
				result := registry.CallDetailed(t.Context(), chat, "code", args)
				if !result.OK {
					t.Fatalf("%s: %s", action, result.Content)
				}
				return result.Content, time.Since(start)
			}
			first, cold := call("definition", file, position.Line, position.Character)
			if outline, _ := call("outline", shadow, 0, 0); !strings.Contains(outline, fixture.name) {
				t.Fatalf("duplicate declaration not recognized: %s", outline)
			}
			warmResult, warm := call("definition", file, position.Line, position.Character)
			if !strings.Contains(first, filepath.Base(target)+":") || first != warmResult {
				t.Fatalf("definition %s / %s", first, warmResult)
			}
			if references, _ := call("references", file, position.Line, position.Character); !strings.Contains(references, filepath.Base(file)+":2") || !strings.Contains(references, filepath.Base(target)+":") {
				t.Fatalf("cross-file references: %s", references)
			}
			if symbols, _ := call("symbols", file, 0, 0); !strings.Contains(symbols, filepath.Base(target)+":") {
				t.Fatalf("cross-file symbol: %s", symbols)
			}
			prior, err := os.ReadFile(target)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(target, append([]byte("\n\n"), prior...), 0o600); err != nil {
				t.Fatal(err)
			}
			changed, _ := call("definition", file, position.Line, position.Character)
			if changed == first || !strings.Contains(changed, filepath.Base(target)+":") {
				t.Fatalf("stale definition: %s", changed)
			}
			t.Logf("definition cold=%s warm=%s, external edit changed the declaration location", cold, warm)
		})
	}
}
