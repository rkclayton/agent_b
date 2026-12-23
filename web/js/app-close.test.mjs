// Item 36r: the close prompt's words.
import assert from "node:assert/strict";
import { test } from "node:test";
import { closeQuestion, workingFor } from "./app-close-words.js";

test("one run names its chat and how long it has worked; two are counted 36r", () => {
  assert.equal(workingFor(30000), "under a minute");
  assert.equal(workingFor(12 * 60000), "12 min");
  assert.equal(workingFor(140 * 60000), "2 h 20 min");
  assert.deepEqual(closeQuestion({ source: "window", runs: [{ label: "Reports", working_ms: 12 * 60000 }] }),
    { question: "Close agent_b and end the run?", message: "“Reports” has been working 12 min. Closing ends the run.", confirmLabel: "Close and end the run" });
  assert.deepEqual(closeQuestion({ source: "window", runs: [{}, {}] }), { question: "Close agent_b and end the runs?", message: "2 runs are working. Closing ends them.", confirmLabel: "Close and end the runs" });
  assert.match(closeQuestion({ source: "update", runs: [{ label: "A" }] }).message, /Updating restarts the app and ends the run\.$/);
});
