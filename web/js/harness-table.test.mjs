import assert from "node:assert/strict";
import fs from "node:fs";
import test from "node:test";

// Item 2ih (d) and (e): what the operator actually reads after a measurement.
//
// The module reaches for page context at import time, so this reads its source
// — the convention the other settings contract tests follow.
const source = fs.readFileSync(new URL("./settings-connections.js", import.meta.url), "utf8");

test("Evaluate shows one grade and nothing else 356", () => {
  const fn = source.slice(source.indexOf("export function renderMeasurement"));
  assert.ok(fn.length > 0, "renderMeasurement is not exported");
  assert.ok(fn.includes("grade ${html(evaluationGrade(measurement))}"), "the grade is not shown");
  for (const gone of ["passed</li>", "tool errors</li>", "ms p95", "window_tokens", "reasoning_on", "decision?.line"]) assert.ok(!fn.slice(0, fn.indexOf("\n}")).includes(gone), `the result still shows ${gone}`);
});

test("an older measurement without a grade gets one from its pass count 356", async () => {
  const grade = source.slice(source.indexOf("export function evaluationGrade"), source.indexOf("export function renderMeasurement"));
  const evaluationGrade = new Function(`${grade.replace("export ", "")}; return evaluationGrade;`)();
  assert.equal(evaluationGrade({ passed: 10, total: 10, briefs_run: 10 }), "A");
  assert.equal(evaluationGrade({ passed: 8, total: 10, briefs_run: 10 }), "B");
  assert.equal(evaluationGrade({ passed: 4, total: 10, briefs_run: 10 }), "F");
  assert.equal(evaluationGrade({ grade: "C" }), "C");
});
