import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import test from "node:test";

const root = resolve(import.meta.dirname, "..");
const spelling = /(?<![\w/\\.-])(?:Agent_b|AgentB|Agent B|agent_B|agentB|agent B|AGENT_B)(?![\w/\\-]|\.[A-Za-z0-9_])/g;
const shared = [
  "cmd/harness/main.go", "cmd/harness/startup_stopped.go", "cmd/harness/desktop_notification_windows.go",
  "cmd/harness/install_box_windows.go", "cmd/harness/startup_failure_windows.go",
  "internal/events/human.go", "internal/events/agent_mail.go", "internal/notifications/manager.go",
  "internal/hostplatform/desktop_notification_darwin.go", "internal/hostplatform/desktop_notification_linux.go",
  "internal/hostplatform/signin_linux.go", "internal/web/voice.go", "internal/web/account.go",
  "internal/web/diagnostics.go", "internal/web/notifications.go", "internal/web/operator_request_windows.go",
  "internal/web/server_core.go", "internal/web/server_state.go", "internal/web/server_actions.go",
  "internal/tools/agent_skill.go", "internal/tools/talk_to_agent.go", "internal/tools/image_timing.go",
  "internal/tools/call_service_request.go", "internal/tools/fetch.go", "internal/tools/interpreter.go",
  "tools/build-macos-desktop.mjs", "tools/build-linux-desktop.mjs", "tools/install-macos-host.sh",
  "tools/check-release-notes.mjs", "README.md", "prompts/system.md",
];

// These exact strings are existing identifiers and diagnostic records. The Windows
// installer and its historical transcript are handled separately from the shared UI.
const identifiers = [
  'filepath.Join(base, "Agent_b")', 'const signInValue = "Agent_b"',
  'records `Agent_b is already running',
];

function violations(file, source) {
  return source.split(/\r?\n/).flatMap((line, index) => {
    if (/^\s*(?:\/\/|\/\*|# )/.test(line) && !file.endsWith(".md")) return [];
    for (const identifier of identifiers) line = line.replace(identifier, "");
    return [...line.matchAll(spelling)].map((match) => `${file}:${index + 1}: ${match[0]}`);
  });
}

test("shared displayed product spelling is agent_b", () => {
  const tracked = execFileSync("git", ["ls-files", "web", "docs", "release-notes"], { cwd: root, encoding: "utf8" }).trim().split("\n");
  const files = [...new Set([...shared, ...tracked.filter((file) =>
    /^web\/.*\.(?:html|js|webmanifest)$/.test(file) || /^docs\/.*\.md$/.test(file) && !file.includes("/audits/") || newReleaseNote(file))])];
  const wrong = files.flatMap((file) => violations(file, readFileSync(resolve(root, file), "utf8")));
  assert.deepEqual(wrong, []);
});

function newReleaseNote(file) {
  const match = /^release-notes\/v(\d+)\.(\d+)\.(\d+)\.md$/.exec(file);
  if (!match) return false;
  const [major, minor, patch] = match.slice(1).map(Number);
  return major > 1 || major === 1 && (minor > 89 || minor === 89 && patch > 3);
}
