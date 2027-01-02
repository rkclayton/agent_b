// The comparison's own tests, run without a model. They check the arithmetic, the resume,
// and the two verdicts the command reaches on evidence: a build against itself shows no
// difference, and a build made worse on purpose reads worse. The number of jobs matters
// here, and not by accident - a sign-flip test over five jobs cannot reach p under 0.05 at
// all, so these tests use the twelve the suite holds.
import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import { historyVerdict, countsInVerdict, tableOf, trialPlan, verdictOf } from "./compare.mjs";

const kinds = ["history", "history", "history", "history", "history", "history", "longread", "longread", "data", "data", "fault", "fault"];
const tasks = [
  ...kinds.map((kind, index) => ({ id: `${kind}-${index + 1}`, name: `A ${kind} job`, kind })),
  { id: "folder-header", name: "A one-line repair", named_paths: ["src/header.mjs"] },
];
const judged = tasks.filter(countsInVerdict);

const trials = (pass, over = {}) => tasks.map((task, job) => ({
  task_id: task.id, form: "terse", trial: 1, pass: pass(task, job), tokens: 1000, tool_calls: 4, tool_errors: 0, elapsed_ms: 60_000, ...over,
}));

test("the ten original one-line repairs do not count in the verdict", () => {
  assert.equal(judged.length, 12, "the tests below are worked out for twelve jobs that can fail");
  assert.deepEqual(tasks.filter((task) => !countsInVerdict(task)).map((task) => task.id), ["folder-header"]);
});

test("the current build against itself shows no difference", () => {
  const same = trials(() => true);
  const result = verdictOf(tableOf({ tasks, old: same, new: same }));
  assert.equal(result.verdict, "no difference shown");
  assert.equal(result.p, 1);
  assert.equal(result.difference, 0);
});

test("a build that passes nothing at all reads worse", () => {
  const result = verdictOf(tableOf({ tasks, old: trials(() => true), new: trials(() => false) }));
  assert.equal(result.verdict, "worse");
  assert.equal(result.p, Number((2 / 4096).toFixed(6)), "every job moved the same way, so only two of the 4096 flips go that far");
  assert.equal(result.difference, -12);
});

test("a build made worse on purpose reads worse", () => {
  // The order's worse build: edit_file always answers with an error. The six repairs stop
  // passing and the reading, totals and fault jobs go on passing, which is what a real
  // regression looks like across jobs.
  const editJobs = new Set(tasks.filter((task) => task.kind === "history").map((task) => task.id));
  const result = verdictOf(tableOf({ tasks, old: trials(() => true), new: trials((task) => !editJobs.has(task.id)) }));
  assert.equal(result.verdict, "worse");
  assert.ok(result.p < 0.05, `p must be under 0.05, it is ${result.p}`);
  assert.equal(result.difference, -6);
});

test("one job out of twelve is chance, not a verdict", () => {
  const result = verdictOf(tableOf({ tasks, old: trials(() => true), new: trials((task, job) => job !== 0) }));
  assert.equal(result.verdict, "no difference shown");
  assert.ok(result.p > 0.05, `one job moving is chance, p is ${result.p}`);
});

test("tokens and time are reported beside the verdict and never inside it", () => {
  const rows = tableOf({ tasks, old: trials(() => true), new: trials(() => true, { tokens: 90_000, elapsed_ms: 900_000 }) });
  assert.equal(verdictOf(rows).verdict, "no difference shown", "ninety times the tokens is not a verdict");
  assert.ok(rows[0].tokens_new > rows[0].tokens_old && rows[0].seconds_new > rows[0].seconds_old, "but they are still reported");
  assert.equal(rows[0].passed_new, rows[0].passed_old);
});

test("a run that stopped halfway does not do a trial twice", () => {
  const done = new Set(["history-1/terse/1", "history-1/terse/2", "history-2/terse/1"]);
  const planned = trialPlan({ tasks: tasks.slice(0, 2), forms: ["terse"], trials: 3, done });
  assert.deepEqual(planned.map((one) => `${one.id}/${one.form}/${one.trial}`),
    ["history-1/terse/3", "history-2/terse/2", "history-2/terse/3"]);
  assert.deepEqual(trialPlan({ tasks: tasks.slice(0, 1), forms: ["terse"], trials: 3, done: new Set(["history-1/terse/1", "history-1/terse/2", "history-1/terse/3"]) }), [],
    "a finished job adds nothing to the plan");
});

test("both registers count as their own trials", () => {
  const planned = trialPlan({ tasks: tasks.slice(0, 1), forms: ["terse", "prose"], trials: 2, done: new Set() });
  assert.equal(planned.length, 4);
  assert.deepEqual(planned.map((one) => `${one.form}/${one.trial}`).sort(), ["prose/1", "prose/2", "terse/1", "terse/2"]);
});

test("tracked comparison history excludes local failure text", () => {
  const error = "command failed in private-folder\nstack";
  assert.equal(historyVerdict(error, "no verdict, " + error), "no verdict, the run stopped (see local comparison.json)");
  assert.equal(historyVerdict("", "worse"), "worse");
});

test("the comparison leaves the prompt and the probing alone", () => {
  const source = fs.readFileSync(new URL("./compare.mjs", import.meta.url), "utf8");
  assert.ok(source.includes("countsInVerdict"), "the verdict must name the jobs it counts");
  assert.ok(!/system_prompt_override|EVAL_SYSTEM_PROMPT/.test(source), "a comparison that replaced the prompt could not measure it");
  assert.ok(!/api\/connections/.test(source), "the comparison leaves the probing to the runner, once per build");
  assert.ok(source.includes("remove-worktree.ps1"), "a worktree is removed by the repository's own remover");
});
