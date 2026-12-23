import assert from "node:assert/strict";
import fs from "node:fs";
import test from "node:test";

import { activitySummary, groupedLifetimeRows, toolUseRows } from "./panel-lifetime.js";

test("tool use sorts by calls then name and computes call share 2ty", () => {
  const tools = ["zero", "three-b", "nine", "three-a"].map((name) => ({ name }));
  const counters = { nine: { calls: 9, failures: 1 }, "three-b": { calls: 3 }, "three-a": { calls: 3 }, zero: {} };
  const rows = toolUseRows(tools, counters);
  assert.deepEqual(rows.map((row) => row.name), ["nine", "three-a", "three-b", "zero"]);
  assert.deepEqual(rows.map((row) => row.share), [60, 20, 20, 0]);
});

test("lifetime figures preserve every former figure under the four required groups 2ty", () => {
  const rows = groupedLifetimeRows({}, () => 0);
  assert.deepEqual([...new Set(rows.map((row) => row.group))], ["Runs", "Approvals", "Context", "Time"]);
  assert.equal(rows.length, 17);
  assert.ok(rows.every((row) => row.figure && row.value !== undefined));
});

test("Activity owns a profile picker, headed tables and a single clear action", () => {
  const markup = fs.readFileSync(new URL("../index.html", import.meta.url), "utf8");
  assert.match(markup, /id="activity-profile"/);
  const navigation = fs.readFileSync(new URL("./settings-navigation.js", import.meta.url), "utf8");
  const header = navigation.match(/if \(section === "activity"\) return ([^\n]+)/)?.[1];
  assert.match(header, /settings-pattern-header[^]*data-activity-picker/);
  assert.doesNotMatch(header, /settings-save|settings-discard|patternHeader/);
  assert.match(markup, /id="activity-ends" class="settings-pattern-card"/);
  for (const heading of ["Average run", "Overall"]) assert.match(markup, new RegExp(`<h3[^>]*>${heading}<`));
  assert.equal([...markup.matchAll(/id="clear-stats"/g)].length, 1);
  assert.doesNotMatch(markup, /id="panel-tool-counters"/);
});

test("Activity averages and totals use the selected profile's recorded counts", () => {
  assert.equal(activitySummary({ runs: 0 }), null);
  const result = activitySummary({
    chats: 2, runs: 10, turns: 44, wall_ms: 1_440_000, prompt_tokens: 84_100_000, cached_tokens: 80_000_000, completion_tokens: 4_700_000,
    run_model_ms: 500, run_tool_ms: 250, run_waiting_ms: 250,
    tools: { read: { calls: 87, failures: 3, last_used: "2026-01-01T12:00:00Z" }, list: { calls: 9, failures: 0 } },
    worker_reliability: { completed: 9, silent: 1, harness_failures: 1 },
  }, [{ name: "read" }, { name: "unused" }]);
  assert.deepEqual(result.average.map((row) => row[1]), ["2.4 min", "4.4", "410,000", "8,000,000", "470,000", "9.6"]);
  assert.deepEqual(result.overall.map((row) => row[1]), ["2", "10", "44", "4.1M / 80M", "4.7M", "96 · 3 failed", "24.0 min"]);
  assert.deepEqual(result.endings, [["finished · 80.0%", 8], ["stopped by you", null], ["model failure", 0, true], ["harness failure", 1, true], ["silent", 1]]);
  assert.deepEqual(result.time, [["model", 50], ["tools", 25], ["waiting on you", 25]]);
  assert.deepEqual(result.used.map(({ name, calls, lastUsed }) => [name, calls, lastUsed]), [["read", 87, "2026-01-01T12:00:00Z"], ["list", 9, "—"]]);
  assert.deepEqual(result.unused, ["unused"]);
});

// item 34x check 4: tokens per second over generating time only, only for the
// runs that recorded it, with their count beside it.
test("the averages card shows tokens per second only over runs that measured generation", () => {
  const base = { chats: 1, runs: 10, turns: 10, wall_ms: 600_000, prompt_tokens: 1000, completion_tokens: 9000, tools: {}, worker_reliability: { completed: 10 } };
  assert.equal(activitySummary(base).average.some(([label]) => label === "speed"), false, "no figure before any run measured it");
  const measured = activitySummary({ ...base, generation_runs: 3, generation_ms: 60_000, generation_tokens: 2_400 }).average;
  assert.deepEqual(measured.find(([label]) => label === "speed"), ["speed", "40.0 tok/s (3 of 10 runs measured)"]);
  assert.deepEqual(activitySummary({ ...base, generation_runs: 1, generation_ms: 2_000, generation_tokens: 50 }).average.find(([label]) => label === "speed"), ["speed", "25.0 tok/s (1 of 10 runs measured)"]);
});
