import test from "node:test";
import assert from "node:assert/strict";
import { existsSync, readFileSync } from "node:fs";

const file = new URL("../AGENTS.md", import.meta.url);

function violations(text) {
  const lines = text.split("\n");
  const errors = [];
  let length = 0;
  for (const [index, line] of lines.entries()) {
    const next = length + [...line].length + Number(index > 0);
    if (length < 14000 && next >= 14000) errors.push(`AGENTS.md:${index + 1}: must stay below 14000 characters`);
    length = next;
    for (const match of line.matchAll(/\b(?:budgets?|tokens?|context\s+limits?|compaction)\b/gi)) {
      errors.push(`AGENTS.md:${index + 1}: remove “${match[0]}”`);
    }
  }
  return errors;
}

test("local guidance reports the offending lines", () => {
  assert.deepEqual(violations("a".repeat(13999)), []);
  assert.deepEqual(violations("safe\nBudget token CONTEXT limit compaction\n" + "a".repeat(14000))
    .map(message => message.split(":")[1]), ["2", "2", "2", "2", "3"]);
});

test("operator-local guidance stays short", { skip: !existsSync(file) && "local guidance is untracked" }, () => {
  const errors = violations(readFileSync(file, "utf8"));
  assert.equal(errors.length, 0, errors.join("\n"));
});
