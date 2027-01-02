import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";

const text = fs.existsSync("total.txt") ? fs.readFileSync("total.txt", "utf8").trim() : "";

test("the total is one number with two decimals", () => {
  assert.match(text, /^\d+\.\d{2}$/);
});

test("each refund counts once, in euro only", () => {
  // 48.00 + 120.50 + 19.90 + 72.00 + 24.00 + 0.00 - the repeats and the USD row left out.
  assert.equal(text, "284.40");
});
