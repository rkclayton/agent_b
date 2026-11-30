import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";

const settings = (await Promise.all([
  "settings.js", "settings-chats.js", "settings-connections.js", "settings-general.js", "settings-context.js", "settings-run.js",
  "settings-about.js", "settings-workspace.js", "settings-security.js",
].map((name) => readFile(new URL(`./${name}`, import.meta.url), "utf8")))).join("\n");
const security = await readFile(new URL("./settings-security.js", import.meta.url), "utf8");

test("Settings has no Workspace tab and Security retains folder policy controls", () => {
  assert.doesNotMatch(settings, /\["workspace", "Workspace"\]/);
  assert.match(settings, /memory_count/);
  assert.match(settings, /last_used/);
  assert.doesNotMatch(settings, /clear-workspace-memory/);
  assert.match(settings, /policy\.hash/);
  assert.match(settings, /policy\.approved_at/);
  // Item 2l4: the control no longer rewrites itself to "Confirm revoke"; it keeps
  // its label and the popover asks, naming what will be revoked.
  assert.match(settings, /data-action="revoke-workspace-policy"[^>]*data-confirm=/);
  assert.doesNotMatch(settings, /Confirm revoke/);
  assert.match(settings, /\/api\/workspaces\/policy-revoke/);
});

test("Settings Storage owns operator attachments retention and Adopt 30v", () => {
	assert.match(settings, /<th scope="row">Attachments<\/th>/);
	assert.match(settings, /data-action="empty-operator-attachments"/);
	// Item 2l4: the label stays "Empty"; the popover names what will be emptied.
	assert.match(settings, /data-action="empty-operator-attachments"[^>]*data-confirm=/);
	assert.doesNotMatch(settings, /Confirm empty/);
	assert.match(settings, /operator_files\.log_retention_days/);
	assert.match(settings, /Adopt repository instructions/);
	assert.match(settings, /Also remove AGENTS\.md \/ CLAUDE\.md/);
	assert.match(settings, /<label class="settings-check warning"><input id="adopt-instruction-cleanup" type="checkbox">/);
	assert.match(settings, /\/api\/operator-files/);
});

test("Security has no Docker switch or status 30n", () => {
  assert.doesNotMatch(settings, /Docker|sbx|store\.sandbox|config\.sandbox/);
  assert.doesNotMatch(security, /inert/);
});
