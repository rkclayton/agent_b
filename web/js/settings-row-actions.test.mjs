import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";
import { splitSource } from "../../tests/split-sources.mjs";

const names = ["settings.js", "settings-connections.js", "settings-general.js", "settings-profiles.js", "settings-security.js", "settings-workspace.js"];
// Windows checks these files out with CRLF, so a boundary written with \n is not
// found there and a slice reads far more of the file than it means to.
const sources = Object.fromEntries(await Promise.all(names.map(async (name) =>
  [name, splitSource(name).replace(/\r\n/g, "\n")])));
const all = Object.values(sources).join("\n");

// Item 2l5 (a) and (g). The operator: "make these icons: save (floppy disk) Test
// (no icon, small caps lettering button robotic) delete (trash can) duplicate (two
// robot heads layered on each other) but all these icons in the line on the right
// side of [the connection]".
test("each model row exposes duplicate and remove", () => {
  const source = sources["settings-connections.js"];
  const start = source.indexOf('<div class="connection-actions" role="cell"><button');
  assert.ok(start >= 0, "the model row has no actions cell");
  const row = source.slice(start, source.indexOf("\n", start));
	assert.doesNotMatch(row, /setting-menu-toggle/);
	assert.match(row, /data-confirm=/);
	for (const action of ["duplicate-connection", "remove-connection"]) {
    assert.match(row, new RegExp(`data-action="${action}"`), `${action} is not on the connection's own line`);
  }
	// Test stays with Eval and Recommended in the form. Opening is the row itself.
  assert.doesNotMatch(row, /data-action="probe"/, "Test is still in the header");
	assert.doesNotMatch(row, /data-action="save-connection"/, "Save is still in the header");
	for (const icon of ["connectionIcons.duplicate", "connectionIcons.trash"]) {
    assert.ok(row.includes(icon), `${icon} is not used in the row`);
  }
  assert.match(row, /connectionIcons\.duplicate\} Duplicate/);
  assert.match(row, /connectionIcons\.trash\} Remove/);
  // Item 2px CHECK 1: the header holds no input element.
  const headerStart = source.indexOf('<div class="${rowClass}"');
  const header = source.slice(headerStart, source.indexOf("</div>${modelDetail", headerStart));
  assert.ok(headerStart >= 0 && header.includes("connection-summary"), "model row is missing");
  assert.doesNotMatch(header, /<input|<select|<textarea/, "the header holds an input");
});

test("the page owns Save and keeps Duplicate and Remove on the row", () => {
  const source = sources["settings-connections.js"];
  const editor = source.slice(source.indexOf("function connectionFields("), source.indexOf("function modelRow("));
	assert.doesNotMatch(editor, /connectionFormActions/);
  assert.match(sources["settings.js"], /data-action="settings-save"/);
	assert.doesNotMatch(editor, /data-action="duplicate-connection"/, "Duplicate survived in the editor");
	assert.doesNotMatch(editor, /data-action="remove-connection"/, "Remove moved into the editor");
	assert.doesNotMatch(editor, /data-action="measure-connection"|"Eval"/, "Eval is still on a Settings page");
});

// Rule 21 (2027-01-02): Eval left Settings. The measuring that remains belongs to
// setup's local model score; what this page offers is Test, Detect and Recommended.
test("Test and Recommended are on the model without opening Sampling, and Eval is not", () => {
  const source = sources["settings-connections.js"];
  const primary = source.match(/const primaryAction = .*$/m)?.[0];
  const recommended = source.match(/const recommendedAction = .*$/m)?.[0];
  assert.match(primary, /data-action="probe"[^]*"Test"/);
  assert.match(recommended, /data-action="recommended-connection"[^]*>Recommended</);
  assert.equal((recommended.match(/<button/g) || []).length, 1);
  assert.match(source, /class="settings-actions model-settings-actions"[^]*\$\{recommendedAction\}[^]*<section class="connection-sampling"/);
  assert.doesNotMatch(source, /measure-connection|"Eval"|renderMeasurement|evaluationGrade/, "the Evaluation Harness is still in the Models page");
});

test("server and model editors commit only on page Save", () => {
  assert.doesNotMatch(all, /data-action="edit-\$\{kind\}-save"/);
  assert.match(sources["settings.js"], /const paths = dirtyPaths\(\)/);
  assert.match(sources["settings.js"], /await saveSettings\(paths, true\)/);
});

// Item 2l4 (a) and (d). Not one remove control rewrites its own label any more, and
// every remaining one that shares the pattern names what it will remove. The
// standing-grant control left with the standing-grants page in item 2tz.
test("no remove control changes its label when armed", () => {
  for (const forbidden of [/Confirm ×/, /Confirm remove/, /Confirm revoke/, /Confirm clear/, /Confirm empty/, /armed\.has\(key\) \? "confirm" : ""/]) {
    assert.doesNotMatch(all, forbidden, `a control still rewrites itself: ${forbidden}`);
  }
  const confirmables = [...all.matchAll(/data-action="(remove-connection|close-session|remove-agent-memory|reset-session|empty-operator-attachments)"[^>]*data-confirm=/g)];
  assert.equal(new Set(confirmables.map(match=>match[1])).size, 5, `expected all five armed controls to name what they remove, found ${confirmables.length}`);
});

// Item 3de: the question is the one card (docs/CARDS.md), and cancelling leaves everything as it was.
test("every removal in Settings asks on the one card and cancels cleanly", () => {
  const settings = sources["settings.js"];
  assert.match(settings, /if \(!Object\.hasOwn\(removalActions, action\)\) return dispatchAction/);
  assert.match(settings, /const answer = await requestConfirmation\([\s\S]{0,400}danger: true, anchor: button/);
  assert.match(settings, /if \(!answer\) return;\n[\s\S]{0,400}dispatchAction\(null, live, action, id\)/, "it acts without an answer");
});

