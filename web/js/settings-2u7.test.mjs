import assert from "node:assert/strict";
import test from "node:test";

import { renderProfilesPage } from "./settings-profiles.js";
import { readServerCommand, renderLanguageServers, renderSkillsGroup } from "./settings-skills.js";

const helpers = {
  html: String,
  attr: String,
  errors: new Map(),
  errorMarkup: message => `<p role="alert">${message}</p>`,
  pendingValue: (_key, saved) => saved, row: (label, control) => `<div>${label}${control}</div>`,
};

const store = {
  active: "chat",
  sessions: { chat: { agent_id: "agent_b", agent_memory_content: "" } },
  config: {
    agents: [
      { name: "agent_b", skills: { shipped: { enabled: true }, added: { enabled: false } } },
      { name: "Review", skills: { shipped: { enabled: false }, added: { enabled: true } } },
    ],
  },
  skills: [
    { name: "shipped", description: "Built in", valid: true, included: true, enabled: true },
    { name: "added", description: "User skill", valid: true, included: false, enabled: false },
  ],
  tools: [{ name: "visualization", description: "Plot recorded data" }],
};
const row = (page, name) => page.split('class="settings-capability-row"').find(part => part.includes(`-skill="${name}"`)) || "";

test("an added skill can be removed and a shipped one cannot", () => {
  const page = renderSkillsGroup({ ...helpers, store });
  assert.match(page, /data-action="skill-add-pick"[^>]*>Add skill folder</);
  assert.match(row(page, "added"), /User skill[^]*data-action="skill-remove" data-id="added"/);
  assert.match(row(page, "shipped"), /Built in/);
  assert.doesNotMatch(row(page, "shipped"), /skill-remove|owned-delete|owned-share/);
  assert.match(page, /No agent has written a skill yet\./);
  assert.match(renderSkillsGroup({ ...helpers, store: { ...store, skills: [] } }), /No added skills/);
});

test("a skill an agent wrote is shared or deleted for that agent", () => {
  const page = renderSkillsGroup({ ...helpers, store, agentData: new Map([["review", { owned: [{ name: "own", description: "Review documents" }] }]]) });
  for (const action of ["owned-share", "owned-delete"]) assert.match(row(page, "own"), new RegExp(`data-action="${action}"[^>]*data-agent-id="review" data-id="own"`));
  assert.match(page, /Written by Review<\/h4>[^]*Review documents[^]*Added by you<\/h4>[^]*Included with agent_b/);
  assert.doesNotMatch(row(page, "own"), /Written by Review/);
});

test("a broken skill and a capture folder that is missing say so", () => {
  const page = renderSkillsGroup({ ...helpers, store: { ...store, skills: [
    { name: "broken", reason: "frontmatter name is missing", valid: false },
    { name: "receipts", description: "Files receipts", valid: true, capture: true, capture_folder: "scans", capture_error: "Folder unavailable." },
  ] } });
  assert.match(row(page, "broken"), /frontmatter name is missing/);
  assert.match(row(page, "receipts"), /Workflow · scans · Folder unavailable\./);
});

test("Each agent card displays its own skills and tools", () => {
  const page = renderProfilesPage({ ...helpers, store, selectedAgent: "agent_b", agentTab: "detail" });
  assert.match(page, /data-agent-card="agent_b"/);
  assert.match(page, /data-agent-card="review"/);
  assert.match(page, /aria-label="Tools"/);
  assert.match(page, /aria-label="Skills"/);
});

test("Add preview names replacement, and a shipped or invalid skill cannot be picked 2u7", () => {
  const page = renderSkillsGroup({ ...helpers, store, skillPreview: { rows: [
    { id: "skill:added", name: "added", valid: true, included: true, existing: true, files: 3 },
    { id: "skill:shipped", name: "shipped", valid: true, included: true, shipped: true },
    { id: "invalid", name: "broken", valid: false, reason: "SKILL.md is missing" },
  ] } });
  assert.match(page, /added[^]*3 files · Replace/);
  assert.match(page, /data-skill-preview-id="skill:added" checked/);
  assert.match(page, /data-skill-preview-id="skill:shipped"\s+disabled/);
  assert.match(page, /included; cannot replace/);
  assert.match(page, /broken[^]*SKILL.md is missing/);
  assert.match(page, /data-action="skill-add-confirm"/);
  const invalid = renderSkillsGroup({ ...helpers, store, skillPreview: { rows: [{ id: "invalid", name: "broken", valid: false, reason: "SKILL.md is missing" }] } });
  assert.doesNotMatch(invalid, /data-action="skill-add-confirm"/);
  assert.match(invalid, /data-action="skill-add-cancel"/);
});

test("each language server shows its state, its one action and its command", () => {
  const page = renderLanguageServers({ ...helpers, store, languageSetup: { rows: [
    { language: "go", state: "missing", can_install: true, command: ["gopls"] },
    { language: "python", state: "ready", command: ["pyright-langserver", "--stdio"] },
    { language: "rust", state: "missing_prerequisite", can_install: true, detail: "Install Rust first" },
  ] } });
  assert.match(page, /Go<[^]*Missing[^]*data-action="code-install" data-id="go"[^>]*>Install</);
  assert.match(page, /Python<[^]*Ready[^]*data-action="code-verify" data-id="python"[^>]*>Recheck</);
  assert.match(page, /value="pyright-langserver"[^]*value="\["--stdio"\]"/);
  assert.match(page, /Install Rust first[^]*data-id="rust" disabled/);
  assert.match(renderLanguageServers({ ...helpers, store }), /Open a chat in a folder with source code/);
});

test("a language server command is a program and a list of strings", () => {
  assert.deepEqual(readServerCommand({ path: " gopls ", args: "" }), ["gopls"]);
  assert.deepEqual(readServerCommand({ path: "node", args: '["a","--stdio"]' }), ["node", "a", "--stdio"]);
  for (const bad of [{ path: "", args: "[]" }, { path: "node", args: "--stdio" }, { path: "node", args: "[1]" }]) assert.throws(() => readServerCommand(bad), /Enter a program/);
});
