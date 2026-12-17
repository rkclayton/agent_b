import assert from "node:assert/strict";
import test from "node:test";

import { formatDuration, formatEndedRunTime, formatRunTime } from "./duration.js";

test("Tool rows share compact millisecond and second duration formatting", () => {
  assert.equal(formatDuration(327), "327 ms");
  assert.equal(formatDuration(5167), "5.2 s");
  assert.equal(formatDuration(null), "");
});

test("a run's time reads 48s, 32m 01s, 1h 05m (388)", () => {
  assert.deepEqual([48_400, 1_921_100, 3_900_000, 0].map(formatRunTime), ["48s", "32m 01s", "1h 05m", "0s"]);
});

test("the end of a run shows minutes and hours", () => {
  assert.deepEqual([20_000, 1_439_300, 3_900_000, 3_600_000].map(formatEndedRunTime), ["<1 min", "24 min", "1 hr 5 min", "1 hr"]);
});
