import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";
import { splitSource } from "../../tests/split-sources.mjs";

const settings = (await Promise.all([
  "settings.js", "settings-chats.js", "settings-connections.js", "settings-general.js", "settings-context.js", "settings-run.js",
  "settings-about.js", "settings-workspace.js", "settings-security.js",
].map((name) => splitSource(name)))).join("\n");
const security = await readFile(new URL("./settings-security.js", import.meta.url), "utf8");

test("Settings has no Workspace tab and Storage retains ordinary folder information", () => {
  assert.doesNotMatch(settings, /\["workspace", "Workspace"\]/);
  assert.match(settings, /memory_count/);
  assert.match(settings, /last_used/);
  assert.doesNotMatch(settings, /clear-workspace-memory/);
  assert.doesNotMatch(settings, /revoke-workspace-policy|policy-revoke/);
});

test("Settings Storage owns operator attachments retention and Adopt 30v", () => {
	assert.match(settings, /row\("Attachments"/);
	assert.match(settings, /patternGroup\("On this PC"/);
	assert.match(settings, /Per result[^]*Per chat[^]*Keep/);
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
