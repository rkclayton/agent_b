import assert from "node:assert/strict";
import test from "node:test";
import { helperLines, liveActivityText } from "./chat-activity.js";

// Item 357 checks 2, 3, 5 and 9.
const at = Date.UTC(2026, 11, 15, 9, 0, 0);
const running = (helpers, extra = {}) => ({ run: { status: "running" }, activity: { active_tool: "delegate", tool_started_at: at, state_started_at: at, helpers, ...extra } });
const pair = [
  { id: "a", ref: "helper-7", task: "Review the tests", status: "running", started_at: at, stage: "call_model", rate: 41 },
  { id: "b", ref: "helper-8", task: "Check the notes", status: "running", started_at: at, tool: "read_file", target: "notes.md" },
];

test("two helpers each read their own time at 1, 10 and 30 seconds 357", () => {
  for (const seconds of [1, 10, 30]) {
    const lines = liveActivityText(running(pair), at + seconds * 1000).split("\n");
    assert.equal(lines.length, 3);
    assert.match(lines[0], /^running delegate · /);
    assert.match(lines[1], new RegExp(`^helper-7 · Review the tests — thinking · 41 tok/s · .*${seconds}s?`));
    assert.match(lines[2], new RegExp(`^helper-8 · Check the notes — running read_file · .*${seconds}s?`));
    assert.equal(lines[1].split(" · ").at(-1), lines[2].split(" · ").at(-1), "both count from their own start");
  }
});

test("one finishing leaves the line and the other reads on 357", () => {
  const before = liveActivityText(running(pair), at + 12_000);
  const after = liveActivityText(running([{ ...pair[0] }]), at + 12_000);
  assert.equal(before.split("\n").length, 3);
  assert.equal(after.split("\n").length, 2);
  assert.match(helperLines({ helpers: [pair[0]] }, at + 12_000), /^helper-7 · Review the tests/);
});

test("a helper waiting for a slot is visible below the parent's current tool", () => {
  const one = running([{ ...pair[0], stage: 'waiting for chat: "Build"', rate: 0 }], { active_tool: "search" });
  const lines = liveActivityText(one, at + 5000).split("\n");
  assert.match(lines[0], /^running search · /);
  assert.match(lines[1], /^helper-7 · Review the tests — waiting for chat: "Build" · /);
});
