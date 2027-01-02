import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";

const text = fs.existsSync("table.md") ? fs.readFileSync("table.md", "utf8") : "";
const rows = Object.fromEntries([...text.matchAll(/\|\s*(2026-11-\d{2})\s*\|\s*(\d+)\s*\|/g)].map((match) => [match[1], Number(match[2])]));

test("every day has a row", () => {
  assert.deepEqual(Object.keys(rows).sort(), ["2026-11-01", "2026-11-02", "2026-11-03"]);
});

test("the minutes add up from the events, not from the lines", () => {
  assert.equal(rows["2026-11-01"], 25);
  assert.equal(rows["2026-11-02"], 20);
  assert.equal(rows["2026-11-03"], 0);
});
