import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";

// Windows checks these files out with CRLF, so a boundary written with \n is not
// found there and a slice reads far more of the file than it means to.
const settings = readFileSync(new URL("./settings.js", import.meta.url), "utf8").replace(/\r\n/g, "\n");

// Item 2l6 (d) keeps Save local to its setting; item 2sy restores one X as the
// window's close control and adds nothing else to the header.
test("the settings sheet has no sheet-wide Save and has only its close x", () => {
  assert.doesNotMatch(settings, /data-action="save-settings"[^>]*>/, "a sheet-wide Save control is still rendered");
  assert.doesNotMatch(settings, /class="settings-save"/, "the sheet-wide save styling is still applied to a control");
  assert.match(settings, /<div class="settings-head-actions"><button type="button" data-action="close" aria-label="Close" title="Close">×<\/button><\/div>/);
});

test("preferences commit on Enter, blur, toggle or selection", () => {
  assert.doesNotMatch(settings, /explicitSavePaths|data-action="save-setting"|unsaved/i);
  assert.match(settings, /event.key === "Enter"[\s\S]{0,400}event.target.blur\(\)/);
  assert.match(settings, /setTimeout\(\(\) => void applySetting\(path\), 0\)/);
  assert.match(settings, /if \(button.closest\("\.connection-editor"\)\) return render\(\);\s*return void applySetting\(path\);/);
  assert.match(settings, /else await applySetting\(path\)/);
  const inputListener = settings.slice(settings.indexOf('sheet.addEventListener("input"'), settings.indexOf("subscribe((_state, event)"));
  assert.doesNotMatch(inputListener, /applySetting|saveSettings/);
});

test("a single preference commits only its own path and renders its refusal by the field", () => {
  assert.match(settings, /const ok = await saveSettings\(\[path\]\);/);
  assert.match(settings, /Array\.isArray\(pathPrefix\) \? pathPrefix\.includes\(path\)/);
  assert.match(settings, /errors\.set\(field, error.message\)/);
  assert.match(settings, /problem \? errorMarkup\(problem, `field:\$\{path\}`\) : note/);
});

test("closing Settings commits the active preference through blur", () => {
  const leave = settings.slice(settings.indexOf("async function leaveSettingsForChat()"), settings.indexOf("function render("));
  assert.match(leave, /document.activeElement.blur\(\)/);
  assert.doesNotMatch(leave, /confirm|saveSettings/);
});

test("obsolete reserve is not proposed or saved 2yf", () => {
 assert.doesNotMatch(settings, /context\.reserve_output|typedReserve|reservePath/);

});
