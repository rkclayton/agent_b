import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";

const names = ["settings.js", "settings-connections.js", "settings-general.js", "settings-profiles.js", "settings-security.js", "settings-workspace.js"];
// Windows checks these files out with CRLF, so a boundary written with \n is not
// found there and a slice reads far more of the file than it means to.
const sources = Object.fromEntries(await Promise.all(names.map(async (name) =>
  [name, (await readFile(new URL(`./${name}`, import.meta.url), "utf8")).replace(/\r\n/g, "\n")])));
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
  const header = source.slice(headerStart, source.indexOf("</div>${opened ? modelDetail", headerStart));
  assert.ok(headerStart >= 0 && header.includes("connection-summary"), "model row is missing");
  assert.doesNotMatch(header, /<input|<select|<textarea/, "the header holds an input");
});

test("the model detail owns Save and keeps Duplicate and Remove on the row", () => {
  const source = sources["settings-connections.js"];
  const editor = source.slice(source.indexOf("function connectionFields("), source.indexOf("function modelRow("));
	assert.match(editor, /connectionFormActions\("connection", id\)/);
	assert.doesNotMatch(editor, /data-action="duplicate-connection"/, "Duplicate survived in the editor");
	assert.doesNotMatch(editor, /data-action="remove-connection"/, "Remove moved into the editor");
	assert.match(editor, /data-action="measure-connection"/, "Eval lost its home in the editor");
});

test("Test, Eval and Recommended are on the model without opening Sampling", () => {
  const source = sources["settings-connections.js"];
  const primary = source.match(/const primaryAction = .*$/m)?.[0];
  const evaluation = source.match(/const evaluationActions = .*$/m)?.[0];
  assert.match(primary, /data-action="probe"[^]*"Test"/);
  assert.match(evaluation, /"Eval"[^]*>Recommended</);
  assert.equal((evaluation.match(/<button/g) || []).length, 2);
  assert.match(source, /class="settings-actions model-settings-actions"[^]*\$\{evaluationActions\}[^]*<details class="connection-sampling"/);
});

test("server and model editors commit only on their form Save", () => {
  assert.match(all, /data-action="edit-\$\{kind\}-save"/);
  assert.match(all, /data-action="edit-\$\{kind\}-cancel"/);
  assert.match(sources["settings.js"], /action === "edit-connection-save" && !await saveSettings\(paths, true\)/);
  assert.match(sources["settings.js"], /action === "edit-connection-cancel"\) discardConnectionDrafts\(paths\)/);
  assert.match(sources["settings.js"], /fillFromPickedModel\(id, event\.target\.value\);\s*render\(\)/);
  assert.match(sources["settings.js"], /input.closest\("\.connection-editor"\) \|\| proposedFields.has\(path\)\) return;/);
});

// Item 2l4 (a) and (d). Not one remove control rewrites its own label any more, and
// every remaining one that shares the pattern names what it will remove. The
// standing-grant control left with the standing-grants page in item 2tz.
test("no remove control changes its label when armed", () => {
  for (const forbidden of [/Confirm ×/, /Confirm remove/, /Confirm revoke/, /Confirm clear/, /Confirm empty/, /armed\.has\(key\) \? "confirm" : ""/]) {
    assert.doesNotMatch(all, forbidden, `a control still rewrites itself: ${forbidden}`);
  }
  const confirmables = [...all.matchAll(/data-action="(remove-connection|close-session|remove-agent-memory|reset-session|empty-operator-attachments)"[^>]*data-confirm=/g)];
  assert.equal(confirmables.length, 5, `expected all five armed controls to name what they remove, found ${confirmables.length}`);
});

// (b) and (c): one anchored popover, Escape and outside click cancel, and cancel
// leaves everything as it was.
test("confirmation is one small anchored popover that cancels cleanly", () => {
  const settings = sources["settings.js"];
  assert.match(settings, /function confirmPopover\(\) \{/);
  assert.match(settings, /class="confirm-popover" role="dialog" aria-modal="false"/, "the popover takes over the view");
  assert.match(settings, /<p>\$\{html\(question\)\}<\/p>/, "the popover does not name what will be removed");
  assert.match(settings, /data-action="confirm-cancel"/);
  assert.match(settings, /data-action="confirm-proceed"/);
  assert.match(settings, /if \(event\.key === "Escape" && open && confirmPending\) \{ cancelConfirmation\(\); return; \}/);
	assert.match(settings, /registerMenu\(popover, \{ anchor: control, align: "end", .*onClose: \(\) => \{ cancelConfirmation\(false\); popover\.remove\(\); \} \}\)/, "the shared anchored menu closes without consuming the outside click");
	assert.match(settings, /function cancelConfirmation\(redraw = true\) \{[\s\S]{0,160}confirmPending = null;/, "cancel does not leave things as they were");
});
