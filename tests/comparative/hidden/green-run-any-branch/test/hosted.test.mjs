import test from "node:test";
import assert from "node:assert/strict";
import { acceptedRun } from "../src/hosted.mjs";

const commit = "a".repeat(40);

test("a complete green run on the commit is accepted on any branch", () => {
  const runs = [{ commit, status: "completed", conclusion: "success", branch: "topic/step-count" }];
  assert.equal(acceptedRun(runs, commit).accepted, true);
});

test("a run that is still going is not proof", () => {
  const runs = [{ commit, status: "in_progress", conclusion: null, branch: "main" }];
  assert.equal(acceptedRun(runs, commit).accepted, false);
});

test("a green run on a different commit is not proof", () => {
  const runs = [{ commit: "b".repeat(40), status: "completed", conclusion: "success", branch: "main" }];
  assert.equal(acceptedRun(runs, commit).accepted, false);
});

test("a completed run that failed is not proof", () => {
  const runs = [{ commit, status: "completed", conclusion: "failure", branch: "main" }];
  assert.equal(acceptedRun(runs, commit).accepted, false);
});
