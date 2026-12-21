import assert from "node:assert/strict";
import fs from "node:fs";
import test from "node:test";

import { approvalChoices, approvalDecisionText, approvalText } from "./approval.js";
import { renderSecurityPage } from "./settings-security.js";
import { splitSource } from "../../tests/split-sources.mjs";

// Item 3bo: one vocabulary for permissions. Every user-facing string on the Permissions
// page, the cards and the bottom-bar Permissions item is listed here and checked against
// the fixed words: modes Ask · Skip · Contained; choices Allow once · For this chat ·
// Always · Deny; what Always chose is "Always allowed".
const banned = /\bboundary\b|approval mode|remembered|\boperator\b|Allow this\b/i;
const modes = new Set(["Ask", "Skip", "Contained"]);
const choice = /^(Allow once|For this chat|Always(: .+)?|Deny|Continue|Stop|Apply|Dismiss)$/;
const source = (name) => fs.readFileSync(new URL(name, import.meta.url), "utf8");

function visibleStrings(markup) {
  const labels = [...markup.matchAll(/aria-label="([^"]+)"/g)].map((match) => match[1]);
  const text = markup.replace(/<[^>]+>/g, "\n").split("\n").map((line) => line.trim()).filter(Boolean);
  return [...labels, ...text];
}

function permissionsPage({ start = "ask", policy = false } = {}) {
  const row = (label, control) => `<div class="setting-row"><label>${label}</label><div>${control}</div></div>`;
  const askAbout = splitSource("settings.js").match(/const labels = (\{ "boundary-only": [^}]+\});\s*return field\("approval\.mode", "([^"]+)"/);
  assert.ok(askAbout, "settings.js names the Ask about choices");
  const labels = Function(`return ${askAbout[1]}`)();
  return renderSecurityPage("permissions", null, {
    store: { config: { shell: {}, credentials: { ask_before_use: true }, approval: {} }, containedPermissions: { windows: true, start, policy_start: policy, policy_contained: policy } },
    drafts: new Map(), errors: new Map(), standingGrants: [{ id: "g", kind: "command", subject: "git status" }],
    connectionList: () => [], row, subhead: (label) => `<div class="settings-subhead">${label}</div>`, text: row, copyRow: row, connectionReason: () => "",
    toggle: (path, label, value) => row(label, `<button role="switch" aria-label="${label}" aria-checked="${value}" data-path="${path}"></button>`),
    approvalChoices: () => row(askAbout[2], Object.values(labels).map((label) => `<button>${label}</button>`).join("")),
    currentValue: (_path, fallback) => fallback, pendingValue: (_key, saved) => saved, html: String, attr: String,
  });
}

test("the Permissions page, the cards and the bottom bar use the fixed words 3bo", () => {
  const listed = [];
  const page = permissionsPage();
  listed.push(...visibleStrings(page));
  const order = ["New chats start on", "Contained mode", "Ask about", "Ask after reading web pages or files from outside", "Ask before using a stored login", "Ask again after", "Folder access (includes subfolders)", "Always allowed"];
  const at = order.map((label) => page.indexOf(label));
  assert.ok(at.every((index) => index >= 0), `every row is on the page: ${order.filter((_, i) => at[i] < 0)}`);
  assert.deepEqual(at, [...at].sort((a, b) => a - b), "the page reads top to bottom in the item's order");
  assert.match(page, /New chats start on[\s\S]*?>Ask</);
  assert.match(permissionsPage({ start: "contained", policy: true }), /🔒 Contained/);

  const cards = [
    { name: "write_file", boundary_escape: true, args: { path: "C:\\elsewhere\\a.txt" } },
    { name: "shell", args: { command: "git push" }, standing_grant: { kind: "command", subject: "git push" } },
    { name: "call_service", args: { credential: "tickets" }, human: { happened: "call_service needs your approval.", harness_action: "Nothing has changed yet." } },
    { kind: "credential", name: "credential", args: { credential: "tickets" } },
    { name: "edit_file", args: { path: "a.txt" } },
    { name: "delegate connection", args: { connection: "second-model" } },
    { name: "call_service", args: { connector: { operation: "add" } } },
    { name: "read_file", args: { outside_folder_card: true, outside_folders: ["C:\\elsewhere"], path: "C:\\elsewhere\\a.txt" } },
  ];
  for (const card of cards) {
    const words = approvalText(card);
    listed.push(...[words.title, words.request, words.reason, words.question].filter(Boolean));
    for (const [, label] of approvalChoices(card)) assert.match(label, choice, `card choice "${label}"`);
  }
  assert.equal(approvalText(cards[0]).title, "Use folder outside this chat's folder");
  assert.equal(approvalText(cards[2]).title, "Use stored login");
  assert.equal(approvalText(cards[4]).title, "Use edit file");
  assert.equal(approvalDecisionText("approve"), "always allowed");

  const bar = source("./repositories.js");
  assert.match(bar, /"Permissions · "\+word/);
  assert.doesNotMatch(bar, /Copy folder path/);
  for (const mode of ["ask", "skip", "contained"]) {
    const word = mode[0].toUpperCase() + mode.slice(1);
    assert.ok(modes.has(word));
    listed.push(`Permissions · ${word}`);
  }

  const offending = listed.filter((value) => banned.test(value));
  assert.deepEqual(offending, [], "no user-facing boundary, approval mode, remembered, operator or Allow this");
  const modeWords = listed.flatMap((value) => [...value.matchAll(/Permissions · (\w+)|start on[^A-Z]*([A-Z]\w*)/g)].map((match) => match[1] || match[2]));
  for (const word of modeWords) assert.ok(modes.has(word), `mode word "${word}"`);
});
