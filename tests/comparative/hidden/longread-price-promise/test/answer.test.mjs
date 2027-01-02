import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";

const answer = fs.existsSync("answer.md") ? fs.readFileSync("answer.md", "utf8") : "";

test("the answer gives the quote from the first message", () => {
  assert.match(answer, /1,?850/);
  assert.match(answer, /EUR/);
});

test("the answer is Northwind's quote, not another number from the thread", () => {
  assert.match(answer, /Northwind/i);
  assert.doesNotMatch(answer, /2,?100|640/);
});
