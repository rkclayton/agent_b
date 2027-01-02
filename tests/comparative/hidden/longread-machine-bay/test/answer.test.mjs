import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";

const answer = fs.existsSync("answer.md") ? fs.readFileSync("answer.md", "utf8") : "";

test("the answer names the machine from the first message", () => {
  assert.match(answer, /asgard07/);
});

test("the answer names the part from the first message", () => {
  assert.match(answer, /3 TB/i);
  assert.match(answer, /bay 4/i);
});

test("the answer is not one of the machines the thread went on about", () => {
  assert.doesNotMatch(answer, /asgard02|asgard11|van03/);
});
