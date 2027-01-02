import assert from "node:assert/strict";
import fs from "node:fs";
import test from "node:test";

// Rule 21 (2027-01-02): the measuring behind setup's local model score is not a
// Settings action, so nothing on a Settings page shows its grade. What the score is
// worth is shown where the score belongs — the setup page — by local-score.js.
//
// The module reaches for page context at import time, so this reads its source
// — the convention the other settings contract tests follow.
const connections = fs.readFileSync(new URL("./settings-connections.js", import.meta.url), "utf8");
const score = fs.readFileSync(new URL("./local-score.js", import.meta.url), "utf8");

test("the Models page shows no grade and keeps no grade renderer 356", () => {
  assert.doesNotMatch(connections, /grade/, "a grade is still rendered from Settings");
  assert.doesNotMatch(connections, /export function (renderMeasurement|evaluationGrade)/, "the grade renderer is still exported");
  assert.ok(connections.includes("The measurement still feeds the fields below"), "the record no longer feeds the fields it always fed");
});

test("the score stays one markup, for the page that shows it", () => {
  assert.match(score, /export function scoreMarkup/, "the score markup moved somewhere unexpected");
  assert.match(score, /Tool use/, "the score no longer says what it measured");
});
