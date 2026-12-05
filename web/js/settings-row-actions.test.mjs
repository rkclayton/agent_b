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
test("each connection row carries duplicate and delete at its right, and no input or save", () => {
  // The slice ends at the actions span's OWN close rather than at the row's closing
  // div: item 2nc (a) puts a refusal line between the two, and an end marker that
  // assumed they were adjacent silently swallowed the editor's markup with it.
  const source = sources["settings-connections.js"];
  const start = source.indexOf('<span class="connection-actions" role="cell"><button');
  // And the end marker is the actions span's OWN close on its own line: item 2nn (c)
  // puts a span inside the Test control, so the first "</span>" after the start is
  // now that one and a slice ending there stops before three of the four controls.
  const row = source.slice(start, source.indexOf("</span>", start) + 7);
  assert.ok(row, "the connection row has no actions span");
	for (const action of ["duplicate-connection", "remove-connection"]) {
    assert.match(row, new RegExp(`data-action="${action}"`), `${action} is not on the connection's own line`);
  }
	// Test stays with Eval and Recommended in the form. Opening is the row itself.
  assert.doesNotMatch(row, /data-action="probe"/, "Test is still in the header");
	assert.doesNotMatch(row, /data-action="save-connection"/, "Save is still in the header");
	for (const icon of ["connectionIcons.duplicate", "connectionIcons.trash"]) {
    assert.ok(row.includes(icon), `${icon} is not used in the row`);
  }
  assert.equal((row.match(/aria-label=/g) || []).length, 2, "not every icon action is labelled");
  // Item 2px CHECK 1: the header holds no input element.
  const headerStart = source.indexOf('<div class="${rowClass}"');
  const header = source.slice(headerStart, source.indexOf("</div>${opened ? modelDetail", headerStart));
  assert.ok(headerStart >= 0 && header.includes("connection-summary"), "model row is missing");
  assert.doesNotMatch(header, /<input|<select|<textarea/, "the header holds an input");
});

test("the editor has no Save, Duplicate or Remove controls", () => {
  const source = sources["settings-connections.js"];
  const editor = source.slice(source.indexOf("function connectionFields("), source.indexOf("function models("));
	assert.doesNotMatch(editor, /data-action="save-connection"/, "Save survived in the editor");
	assert.doesNotMatch(editor, /data-action="duplicate-connection"/, "Duplicate survived in the editor");
	assert.doesNotMatch(editor, /data-action="remove-connection"/, "Remove moved into the editor");
	assert.match(editor, /data-action="measure-connection"/, "Eval lost its home in the editor");
});

test("Test stays primary and Eval and Recommended remain adjacent under Advanced 2yg", () => {
  const source = sources["settings-connections.js"];
  const start = source.indexOf('<div class="connection-primary-actions settings-actions">');
  const actions = source.slice(start, source.indexOf("</div>", start));
  assert.ok(start >= 0, "the primary action line is missing");
  assert.match(actions, /"Test"/);
  assert.equal((actions.match(/<button/g) || []).length, 1);
  const advanced = source.slice(source.indexOf("const advancedActions"), source.indexOf("return `<div class=\"connection-fieldset connection-primary\""));
  assert.match(advanced, /"Eval"[^]*>Recommended</);
  assert.equal((advanced.match(/<button/g) || []).length, 2);
  assert.match(source, /<details class="connection-defaults"[^]*\$\{advancedActions\}/);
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
	assert.match(settings, /registerMenu\(popover, \{ anchor: control, onClose: \(\) => \{ cancelConfirmation\(false\); popover\.remove\(\); \} \}\)/, "a press outside removes the popover without rebuilding the pressed control before its click");
	assert.match(settings, /function cancelConfirmation\(redraw = true\) \{[\s\S]{0,160}confirmPending = null;/, "cancel does not leave things as they were");
});
