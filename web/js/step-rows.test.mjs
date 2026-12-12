// Item 36q: the rows of an opened step list.
import assert from "node:assert/strict";
import test from "node:test";
import { commandRowLabel, commandRowLive, commandRowTime, newestRows, repeatedWorkRows, responseBlocks, responseStepOutcome, workRows } from "./chat-response-groups.js";

let seq = 0;
const thoughtOf = (n) => ({ type: "agent", key: `turn:${n}`, reasoning: `Step ${n}: I decide what to do next.`, reasoningTokens: 9, thinkingMS: 9000, done: true });
const call = (name, args, extra = {}) => ({ type: "tool", key: `tool:${++seq}`, run_id: "r1", name, args, result: { ok: true, ms: 1000 }, ...extra });
const processUse = (id) => [
  [call("process", { action: "start", command: `gradlew compile ${id}` }, { content: `started ${id}` })],
  [call("process", { action: "wait", id, timeout_s: 10 })],
  [call("process", { action: "read", id })],
];
const edits = (a, b) => [call("edit_file", { path: "AccessibilityTest.kt", old_string: a, new_string: "x" }), call("edit_file", { path: "AccessibilityTest.kt", old_string: b, new_string: "y" })];
// his capture: 19 replies, each a thought then its calls — four uses of a background command as
// start, wait, read; three replies of two edits each; four other steps
function captureShape() {
  const replies = [
    [call("write_file", { path: "AccessibilityTest.kt", content: "" })],
    ...processUse("p1"), edits("a1", "a2"), [call("list_dir", { path: "." })],
    ...processUse("p2"), edits("a3", "a4"),
    ...processUse("p3"), [call("read_file", { path: "AccessibilityTest.kt" })], edits("a5", "a6"),
    ...processUse("p4"), [call("search", { target: "name", path: ".", pattern: "Test" })],
  ];
  return replies.flatMap((calls, n) => [thoughtOf(n), ...calls]);
}
const steps = (items) => responseBlocks(items).flatMap((block) => block.steps);
const shown = (item) => item?.type !== "work-boundary" && (item?.type !== "agent" || item.reasoning || item.reasoningTokens);

test("W0: the capture's shape draws 38 rows the way v1.60.160 builds them 36q", () => {
  const rows = repeatedWorkRows(steps(captureShape())).filter((row) => row.kind === "adjacent-group" || shown(row));
  assert.equal(rows.length, 38);
});

test("the capture's shape draws 11 rows: no thought rows, four command rows, three edit rows, four others 36q", () => {
  const rows = workRows(steps(captureShape())).filter((row) => row.kind !== "step" || shown(row.item));
  assert.equal(rows.length, 11);
  assert.equal(rows.filter((row) => row.kind === "command").length, 4);
  assert.equal(rows.filter((row) => row.kind === "repeat" && row.units[0].item.name === "edit_file").length, 3);
  assert.equal(rows.filter((row) => row.kind === "step").length, 4);
  assert.ok(rows.every((row) => row.kind !== "step" || row.item.type === "tool"), "no thought row");
  // (e) nothing is lost: every thought and call is reachable from a row
  const reachable = rows.flatMap((row) => (row.units || [row]).flatMap((unit) => [unit.item.key, unit.thought?.key].filter(Boolean)));
  assert.equal(reachable.length, steps(captureShape()).length);
});

test("a step carries its thought; a turn's last thought with no call keeps its row 36q", () => {
  const items = [thoughtOf(1), call("read_file", { path: "a.txt" }), thoughtOf(2)];
  const rows = workRows(steps(items));
  assert.equal(rows.length, 2);
  assert.equal(rows[0].item.name, "read_file");
  assert.equal(rows[0].thought.reasoning, "Step 1: I decide what to do next.");
  assert.equal(rows[1].item.reasoning, "Step 2: I decide what to do next.");
  assert.equal(rows[1].thought, undefined);
});

test("one background command used as start, wait, read, read, kill is one row with a live state and the whole time 36q", () => {
  const id = "p9";
  const items = [
    thoughtOf(1), call("process", { action: "start", command: "gradlew assembleDebug --info" }, { content: `started ${id}` }),
    thoughtOf(2), call("process", { action: "wait", id }), thoughtOf(3), call("process", { action: "read", id }),
    thoughtOf(4), call("process", { action: "read", id }),
  ];
  let rows = workRows(steps(items));
  assert.equal(rows.length, 1);
  assert.equal(rows[0].kind, "command");
  assert.equal(commandRowLabel(rows[0].units), "Ran gradlew assembleDebug --info");
  assert.equal(commandRowLive(rows[0].units), true, "running until it is killed");
  items.push(thoughtOf(5), call("process", { action: "kill", id }));
  rows = workRows(steps(items));
  assert.equal(rows[0].units.length, 5, "opened, five calls with their own times");
  assert.equal(commandRowLive(rows[0].units), false);
  // five calls of 1 s and the four thoughts between them: from the start to the last call
  assert.equal(commandRowTime(rows[0].units), 5 * 1000 + 4 * 9000);
  // two different commands are two rows
  const other = [call("process", { action: "start", command: "npm test" }, { content: "started p10" }), call("process", { action: "read", id: "p10" })];
  assert.equal(workRows(steps([...items, ...other])).length, 2);
});

test("a live turn merges three consecutive edits of one file as they happen 36q", () => {
  const items = [];
  const counts = [];
  for (const n of [1, 2, 3]) {
    items.push(thoughtOf(n), call("edit_file", { path: "steps.txt", old_string: `a${n}`, new_string: `b${n}` }));
    const rows = workRows(steps(items));
    counts.push(rows.length === 1 && rows[0].kind === "repeat" ? rows[0].units.length : rows.length === 1 ? 1 : -rows.length);
  }
  assert.deepEqual(counts, [1, 2, 3]);
  // a call still running is its own row until it returns
  items.push(thoughtOf(4), { ...call("edit_file", { path: "steps.txt", old_string: "a4", new_string: "b4" }), result: undefined });
  assert.equal(workRows(steps(items)).length, 2);
});

test("a nonzero wait is one failed verification after repeated reads and ancillary success 37a", () => {
  const id = "fixture-command", result = { ok: true, command_outcome: {
    id, run: "r1", state: "exited", exit: 1, purpose: "verification", operation: "fixture", elapsed_ms: 4300,
  } };
  const start = call("process", { action: "start", command: "npm test" }, { content: `started ${id}` });
  const wait = call("process", { action: "wait", id }, { result });
  const read = call("process", { action: "read", id }, { result });
  const units = workRows([start, wait, read])[0].units;
  assert.match(commandRowLabel(units), /^Exit 1 · Ran/);
  assert.equal(commandRowLive(units), false);
  assert.equal(commandRowTime(units), 4300);
  assert.deepEqual(responseStepOutcome([start, wait, read, call("list_dir", { path: "." })], { movedPast: true }), { alarm: true, retried: 0 });
  const again = call("process", { action: "wait", id: "retry" }, { result: { ...result, command_outcome: { ...result.command_outcome, id: "retry", exit: 0 } } });
  assert.deepEqual(responseStepOutcome([start, wait, read, again], { movedPast: true }), { alarm: false, retried: 1 });
});

test("sixty rows show the newest thirty and 30 earlier steps; opened, all sixty 36q", () => {
  const rows = Array.from({ length: 60 }, (_, n) => ({ key: n }));
  const closed = newestRows(rows);
  assert.equal(closed.earlier, 30);
  assert.deepEqual(closed.rows.map((row) => row.key), Array.from({ length: 30 }, (_, n) => n + 30));
  assert.equal(newestRows(rows, true).rows.length, 60);
  assert.equal(newestRows(rows.slice(0, 30)).earlier, 0);
});
