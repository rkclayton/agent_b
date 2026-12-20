import assert from "node:assert/strict";
import test from "node:test";
import { runningHelpers, liveActivityText } from "./chat-activity.js";

// Item 3bk: helpers have heads; the text is only the main run.
const at = Date.UTC(2026, 11, 15, 9, 0, 0);
const running = (helpers, extra = {}) => ({ run: { status: "running" }, activity: { active_tool: "delegate", tool_started_at: at, state_started_at: at, helpers, ...extra } });
const pair = [
  { id: "a", ref: "helper-7", task: "Review the tests", status: "running", started_at: at, stage: "call_model", rate: 41 },
  { id: "b", ref: "helper-8", task: "Check the notes", status: "running", started_at: at, tool: "read_file", target: "notes.md" },
];

test("main waiting line stays singular across two active helpers", () => {
  for (const seconds of [1, 10, 30]) {
    const line = liveActivityText(running(pair), at + seconds * 1000);
    assert.match(line, /^waiting for helpers · /);
    assert.doesNotMatch(line, /\n|helper-7|helper-8|tok\/s/);
    assert.deepEqual(runningHelpers(running(pair).activity), pair);
  }
});

test("settled helpers disappear individually and legacy running delegate is shown", () => {
  const done = {...pair[1],status:"done"};
  assert.deepEqual(runningHelpers({helpers:[pair[0],done],delegate:done}), [pair[0]]);
  assert.deepEqual(runningHelpers({helpers:[],delegate:pair[1]}), [pair[1]]);
  assert.deepEqual(runningHelpers({helpers:[done]}), []);
});

test("a helper waiting for a slot adds no text to the parent's tool", () => {
  const one = running([{ ...pair[0], stage: 'waiting for chat: "Build"', rate: 0 }], { active_tool: "search" });
  assert.match(liveActivityText(one, at + 5000), /^running search · /);
  assert.doesNotMatch(liveActivityText(one, at + 5000), /\n|Build|helper-7/);
});
