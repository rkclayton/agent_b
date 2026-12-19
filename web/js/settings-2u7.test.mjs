import assert from "node:assert/strict";
import test from "node:test";

import { renderProfilesPage } from "./settings-profiles.js";
import { renderSkillsPage } from "./settings-skills.js";

const helpers = {
  html: String,
  attr: String,
  subhead: (label) => `<h2>${label}</h2>`,
  pendingValue: (_key, saved) => saved, row: (label, control) => `<div>${label}${control}</div>`, renderSkills: (id) => `<section data-skill-agent="${id}"></section>`,
  expanded: new Set(["skill:shipped", "skill:added"]),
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

test("Skills is profile-scoped and protects shipped skills 2u7", () => {
  const page = renderSkillsPage({ ...helpers, store, selectedAgent: "agent_b" });
  assert.match(page, /<section [^>]*aria-label="Skills">[^]*<section [^>]*aria-label="Tools">/);
  assert.match(page, /aria-label="Skills" aria-checked="true" data-action="skills-master"/);
  assert.match(page, /data-capability-id="skill:shipped"[^]*capability-main[^]*role="switch"/);
  assert.match(page, /data-capability-id="tool:visualization"[^]*capability-main[^]*role="switch"[^]*disabled/);
  assert.match(page, /data-agent-id="agent_b"/);
  assert.match(page, /data-id="shipped"[^>]*aria-checked="true"|aria-checked="true"[^>]*data-id="shipped"/);
  assert.doesNotMatch(page.slice(page.indexOf('data-capability-id="skill:shipped"'), page.indexOf('data-capability-id="skill:added"')), />Remove</);
  assert.match(page.slice(page.indexOf('data-capability-id="skill:added"'), page.indexOf('aria-label="Tools"')), />Remove</);
  assert.match(page, /data-action="skill-add-pick"[^>]*>Add skill/);
  assert.doesNotMatch(page, /Hermes/i);

  const review = renderSkillsPage({ ...helpers, store, selectedAgent: "review" });
  assert.match(review, /data-agent-id="review"/);
  assert.match(review, /data-id="added"[^>]*aria-checked="true"|aria-checked="true"[^>]*data-id="added"/);
});

test("Navigate code keeps the saved tool key on its switch", () => {
  for (const enabled of [true, false]) {
    const agent = { name: "Review", toolset: enabled ? ["code"] : [] };
    const settings = { ...store, config: { agents: [agent] }, tools: [{ name: "code" }] };
    const page = renderSkillsPage({ ...helpers, store: settings, selectedAgent: "review" });
    assert.match(page, /Navigate code/);
    assert.ok(page.includes(`aria-label="Navigate code" aria-checked="${enabled}" data-action="tool-toggle" data-id="code"`));
  }
});

test("Each agent card displays its own skills and tools", () => {
  const page = renderProfilesPage({ ...helpers, store, selectedAgent: "agent_b", agentTab: "detail", errors: new Map() });
  assert.match(page, /data-agent-card="agent_b"/);
  assert.match(page, /data-agent-card="review"/);
  assert.match(page, /aria-label="Tools"/);
  assert.match(page, /aria-label="Skills"/);
});

test("Add preview names replacement and disables included replacement 2u7", () => {
  const page = renderSkillsPage({
    ...helpers,
    store,
    selectedAgent: "agent_b",
    skillPreview: { rows: [
      { id: "skill:added", name: "added", valid: true, included: true, existing: true, files: 3 },
      { id: "skill:shipped", name: "shipped", valid: true, included: true, shipped: true },
      { id: "invalid", name: "broken", valid: false, reason: "SKILL.md is missing" },
    ] },
  });
  assert.match(page, /added[\s\S]*3 files · Replace/);
  assert.match(page, /skill:shipped" checked disabled/);
  assert.match(page, /included; cannot replace/);
  assert.match(page, /broken[\s\S]*SKILL.md is missing/);
});

test("A replacement asks for Save and an invalid skill cannot be saved 2u7", () => {
  const replacement = renderSkillsPage({ ...helpers, store, selectedAgent: "agent_b", skillPreview: { rows: [
    { id: "skill:added", name: "added", description: "New copy", valid: true, included: true, existing: true },
  ] } });
  assert.match(replacement, / · Replace[\s\S]*data-action="skill-add-confirm">Save</);
  assert.match(replacement, /data-action="skill-add-cancel">Cancel</);
  const invalid = renderSkillsPage({ ...helpers, store, selectedAgent: "agent_b", skillPreview: { rows: [
    { id: "invalid", name: "broken", valid: false, reason: "SKILL.md is missing" },
  ] } });
  assert.doesNotMatch(invalid, /data-action="skill-add-confirm"/);
  assert.match(invalid, /data-action="skill-add-cancel">Cancel</);
});

test("Long descriptions are visible and unavailable skills explain their disabled switch", () => {
  const description = "x".repeat(300);
  const varied = { ...store, skills: [
    ...store.skills,
    { name: "long", description, valid: true, included: false },
    { name: "broken", reason: "frontmatter name is missing", valid: false, included: false },
  ] };
  const closed = renderSkillsPage({ ...helpers, store: varied, selectedAgent: "agent_b" });
  assert.match(closed, new RegExp(description));
  assert.match(closed, /data-capability-id="skill:broken"[\s\S]*?frontmatter name is missing[\s\S]*?aria-label="broken"[^>]*disabled title="Unavailable"/);
  const opened = renderSkillsPage({ ...helpers, store: varied, selectedAgent: "agent_b", expanded: new Set(["skill:long"]) });
  assert.match(opened, new RegExp(description));
});
