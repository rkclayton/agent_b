import assert from "node:assert/strict";
import test from "node:test";

import { renderProfilesPage } from "./settings-profiles.js";
import { renderSecurityPage } from "./settings-security.js";

// The Security page became Permissions, Credentials, Phone and Advanced (item 30v).
const securityPages = (context) => ["permissions", "credentials", "phone", "advanced"].map((page) => renderSecurityPage(page, null, context)).join("");

const row = (label, control) => `<div class="setting-row"><label>${label}</label><div>${control}</div></div>`;
const subhead = (label) => `<div class="settings-subhead">${label}</div>`;
const context = () => ({
  store: {
    active: "s",
    sessions: { s: { agent_memory_content: "- 2026-10-12 preference text [scope: user]" } },
    config: {
      agents: [{ name: "agent_b" }],
      profiles: { active: "one", names: ["one", "two"] },
      shell: { trusted_folders: [{ path: "C:\\work", added_at: "2026-10-12T00:00:00Z", source: "settings" }] },
      approval: { unattended: true },
    },
    shell_credential: {}, shell_identity: {},
  },
  expanded: new Set(), armed: new Set(), drafts: new Map(), errors: new Map(), actionDrafts: new Map(), standingGrants: [{ id: "host:x", kind: "host", subject: "x" }],
  currentValue: (_path, saved) => saved, pendingValue: (_key, saved) => saved, renderSkills: () => "", row, subhead, html: String, attr: String, toggle: () => "", text: () => "", copyRow: row,
  approvalChoices: () => "", connectionList: () => [], connectionReason: () => "", selectedHardeningConnectionID: () => "", operatorStatusView: () => ({ active: false, label: "off", src: "", srcset: "" }),
  serviceAccountStatus: { loaded: false }, serviceAccountSteps: [], hardeningStatus: { loaded: false, acl: {}, firewall: {} }, credentialList: [],
});

test("Agents shows scoped facts on the agent card", () => {
  const view = { ...context(), selectedAgent: "agent_b", memoryAgent: "agent_b", agentData: new Map([["agent_b", { facts: [{ date: "2026-10-12", layer: "private", text: "preference text", reference: "fixture" }] }]]) };
  const page = renderProfilesPage({ ...view, agentTab: "memory" });
  assert.match(page, /Date[\s\S]*Scope[\s\S]*Fact[\s\S]*Actions/);
  assert.match(page, /2026-10-12[\s\S]*Agent private[\s\S]*preference text/);
  assert.doesNotMatch(page, /Create user|switch-profile|rename-profile/);
});

test("Security removes unattended and standing grants, tables Allowed Directories, and ends in Experimental 2tz", () => {
  const page = securityPages(context());
  assert.doesNotMatch(page, /Unattended|Standing grants/);
  assert.match(page, /Folder access \(includes subfolders\)[\s\S]*<th>Folder<\/th>[\s\S]*<th>Added<\/th>/);
  const heads = [...page.matchAll(/(?:settings-subhead[^>]*>|settings-pattern-label[^>]*><h3>)([^<]+)</g)].map((match) => match[1]);
  assert.deepEqual(heads, ["Asking", "Folder access (includes subfolders)", "Always allowed", "Keys and sign-ins", "Connectors", "Paired phone", "Experimental"]);
  assert.equal(heads.at(-1), "Experimental");
});

test("Allowed Directories draws paths as text and marks a non-path 2vj", () => {
  const value = context(); value.store.config.shell.trusted_folders.push({ path: "not-a-path", source: "settings" });
  const page = securityPages(value);
  assert.match(page, /class="allowed-directory-path"[^>]*title="C:\\work"[^>]*>C:\\work<\/span>/);
  assert.match(page, /not-a-path[\s\S]*not a path/);
  assert.doesNotMatch(page, /id="trusted-folder-0"[^>]*<input/);
});

test("Credentials filters saved names without changing stored entries", () => {
  const view = context();
  view.credentialList = [{ name: "North", kind: "key" }, { name: "South", kind: "google" }];
  const page = query => renderSecurityPage("credentials", null, { ...view, credentialQuery: query });
  assert.match(page("orTH"), /data-credential-name="North"/);
  assert.doesNotMatch(page("orTH"), /data-credential-name="South"/);
  assert.match(page("absent"), /No matching keys or sign-ins/);
  assert.match(page(""), /data-credential-name="South"/);
});
