import test from "node:test";
import assert from "node:assert/strict";
import { countSteps } from "../src/steps.mjs";

test("a command started with the call operator is one step", () => {
  assert.equal(countSteps("& 'C:\Program Files\Tool\run.ps1' -Force"), 1);
});

test("two commands on one line are two steps", () => {
  assert.equal(countSteps("& run.ps1 -Force; echo done"), 2);
});

test("a plain command is one step", () => {
  assert.equal(countSteps("git status"), 1);
});

test("a call operator with nothing after it is no step", () => {
  assert.equal(countSteps("&"), 0);
});
