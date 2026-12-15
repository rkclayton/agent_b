import assert from "node:assert/strict";
import test from "node:test";
import { helperLines, liveActivityText } from "./chat-activity.js";

// Item 357 checks 2, 3, 5 and 9.
const at = Date.UTC(2026, 11, 15, 9, 0, 0);
const running = (helpers, extra = {}) => ({ run: { status: "running" }, activity: { active_tool: "delegate", tool_started_at: at, state_started_at: at, helpers, ...extra } });
const pair = [
  { id: "a", status: "running", started_at: at, stage: "call_model", rate: 41 },
  { id: "b", status: "running", started_at: at, tool: "read_file", target: "notes.md" },
];

test("two helpers each read their own time at 1, 10 and 30 seconds 357", () => {
  for (const seconds of [1, 10, 30]) {
    const lines = liveActivityText(running(pair), at + seconds * 1000).split("\n");
    assert.equal(lines.length, 2);
    assert.match(lines[0], new RegExp(`^helper 1 — thinking · 41 tok/s · .*${seconds}s?`));
    assert.match(lines[1], new RegExp(`^helper 2 — running read_file · .*${seconds}s?`));
    assert.equal(lines[0].split(" · ").at(-1), lines[1].split(" · ").at(-1), "both count from their own start");
  }
});

test("one finishing leaves the line and the other reads on 357", () => {
  const before = liveActivityText(running(pair), at + 12_000);
  const after = liveActivityText(running([{ ...pair[0] }]), at + 12_000);
  assert.equal(before.split("\n").length, 2);
  assert.equal(after.includes("\n"), false);
  assert.equal(helperLines({ helpers: [pair[0]] }, at + 12_000), "");
});

test("one helper alone reads as before, with its speed in place 357", () => {
  const one = running([pair[0]], { delegate: { id: "a", status: "running", stage: "call_model", turn: 3 } });
  assert.match(liveActivityText(one, at + 5000), /^delegate — thinking · 41 tok\/s · turn 3 · /);
  const quiet = running([{ ...pair[0], rate: 0 }], { delegate: { id: "a", status: "running", stage: "call_model", turn: 3 } });
  assert.match(liveActivityText(quiet, at + 5000), /^delegate — thinking · turn 3 · /);
});
