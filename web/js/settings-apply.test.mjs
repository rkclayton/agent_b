import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { splitSource } from "../../tests/split-sources.mjs";

// Windows checks these files out with CRLF, so a boundary written with \n is not
// found there and a slice reads far more of the file than it means to.
const settings = splitSource("settings.js").replace(/\r\n/g, "\n");

// Item 2l6 (d) keeps Save local to its setting; item 2sy restores one X as the
// window's close control and adds nothing else to the header.
test("the settings sheet has no sheet-wide Save and has only its close x", () => {
  assert.doesNotMatch(settings, /data-action="save-settings"[^>]*>/, "a sheet-wide Save control is still rendered");
  assert.doesNotMatch(settings, /class="settings-save"/, "the sheet-wide save styling is still applied to a control");
  assert.match(settings, /<div class="settings-head-actions"><button type="button" data-action="close" aria-label="Close" title="Close">×<\/button><\/div>/);
});

test("preferences are drafts until page Save", () => {
  assert.match(settings, /data-action="settings-save"/);
  assert.match(settings, /const paths = dirtyPaths\(\)/);
  assert.match(settings, /await saveSettings\(paths, true\)/);
  assert.match(settings, /errors\.set\(field, error.message\)/);
  const listeners = settings.slice(settings.indexOf('sheet.addEventListener("input"'), settings.indexOf("subscribe((_state, event)"));
  assert.doesNotMatch(listeners, /applySetting|saveSettings/);
});

test("closing Settings prompts to save or discard drafts", () => {
  assert.match(settings, /async function leaveSettingsForChat\(\) \{\s*if \(!await confirmSettingsDeparture\(\)\) return;/);
  assert.match(settings, /cancelLabel: "Leave without saving"/);
});

test("obsolete reserve is not proposed or saved 2yf", () => {
 assert.doesNotMatch(settings, /context\.reserve_output|typedReserve|reservePath/);

});
