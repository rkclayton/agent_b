import assert from "node:assert/strict";
import test from "node:test";

import { RECOVERY_NOTE_HEADER, liveActivityLook, liveActivityText, modelRequestText, settledTokens, showsStreamCaret, streamingAnswerText } from "./chat-activity.js";
import { readFileSync } from "node:fs";

// item 34x: the head's three states — waiting, answering, settled.
test("the head line waits, then shows the answer's rate, then its total", () => {
  assert.equal(modelRequestText({ stream: {} }, { detail: "connected; waiting for model response" }), "waiting for model response");
  assert.equal(modelRequestText({ stream: { total_chars: 360, reasoning_chars: 0, rate: 52, rate_started_at: 10 } }), "writing · ~52 tok/s");
  assert.equal(settledTokens({ sent: 9000, cached: 8000, written: 1234 }), " · 1,234 tokens");
  assert.equal(settledTokens({ sent: 10, cached: 0, written: 0 }), "", "no figure when the server reported none");
  assert.equal(settledTokens(undefined), "");
});

const running = (activity) => ({ run: { status: "running" }, activity });

test("the robot look comes from the same live facts, one row per doing 2tj", () => {
  for (const [look, activity] of [
    ["reading", { stage: "call_model", stage_state: "enter", progress: { processed: 2048 }, stream: {} }],
    ["reading", { stage: "call_model", stage_state: "enter", progress: {}, stream: {} }],
    ["thinking", { stage: "call_model", stage_state: "enter", progress: {}, stream: { reasoning_chars: 605, total_chars: 605 } }],
    ["writing", { stage: "call_model", stage_state: "enter", progress: {}, stream: { reasoning_chars: 605, total_chars: 750 } }],
    ["writing", { stage: "call_model", stage_state: "enter", progress: {}, stream: { tool_calls: [{ name: "shell" }] } }],
    ["tool", { stage: "execute", stage_state: "enter", active_tool: "read_file" }],
    ["compacting", { stage: "compact", stage_state: "enter" }],
    ["", { stage: "assemble", stage_state: "enter" }],
  ]) assert.equal(liveActivityLook(running(activity)), look);
  assert.equal(liveActivityLook({ run: { status: "idle" }, activity: {} }), "");
});

test("live activity gives each model phase a measured status", () => {
  assert.equal(liveActivityText(undefined), "");
  assert.equal(liveActivityText(running({ stage: "call_model", stage_state: "enter", progress: { total: 14000, processed: 2868, cache: 1200 }, stream: {} })), "reading 2.9k of 14k, 1.2k cached · 0s");
	assert.equal(liveActivityText(running({ stage: "call_model", stage_state: "enter", progress: {}, stream: {} })), "connecting · 0s");
	assert.equal(liveActivityText({ ...running({ stage: "call_model", stage_state: "enter", progress: {}, stream: {} }), model_busy: { detail: "connected; waiting for model response" } }), "waiting for model response · 0s");
	assert.equal(liveActivityText({ ...running({ stage: "call_model", stage_state: "enter", progress: {}, stream: {} }), model_busy: { detail: "loading model" } }), "loading model · 0s");
  // item 34x: the response's average rate, estimated, replaces the growing count
  assert.equal(modelRequestText({ stream: { reasoning_chars: 605, total_chars: 605, rate: 37, rate_started_at: 1 } }), "thinking · ~37 tok/s");
  assert.equal(modelRequestText({ stream: { reasoning_chars: 605, total_chars: 750, rate: 41, rate_started_at: 1 } }), "writing · ~41 tok/s");
  assert.equal(modelRequestText({ stream: { reasoning_chars: 0, total_chars: 4, rate: 0, rate_started_at: 0 } }), "writing");
  assert.equal(modelRequestText({ stream: { tool_calls: [{ name: "run_script", argument_bytes: 12400, started_at: 1000, last_chunk_at: 131000 }] } }), "calling run_script · 12 kB · 2m 10s");
  assert.equal(modelRequestText({}, { detail: "model unreachable · trying again · try 2 of 4" }), "model unreachable · trying again · try 2 of 4");
  assert.equal(liveActivityText(running({ stage: "execute", stage_state: "enter", active_tool: "read_file" })), "running read_file · 0s");
  assert.equal(liveActivityText(running({ stage: "execute", stage_state: "enter" })), "running tool — target unknown · 0s");
  assert.equal(liveActivityText(running({ state_started_at: 1_000, stage: "compact", stage_state: "enter" }), 4_000), "compacting — fitting context to the model window · 3s");
});

test("live activity names the known wait after an exited stage without retaining that stage", () => {
  assert.equal(liveActivityText(running({ stage: "assemble", stage_state: "exit" })), "waiting for model · 0s");
  assert.equal(liveActivityText(running({ stage: "call_model", stage_state: "exit" })), "waiting for response parsing · 0s");
  assert.equal(liveActivityText(running({ stage: "parse", stage_state: "exit" })), "waiting for next action · 0s");
  assert.equal(liveActivityText(running({ stage: "dispatch", stage_state: "exit" })), "waiting for tool execution · 0s");
  assert.equal(liveActivityText(running({ stage: "execute", stage_state: "exit" })), "waiting for result recording · 0s");
  assert.equal(liveActivityText(running({ stage: "append", stage_state: "exit" })), "recording result · 0s");
  assert.equal(liveActivityText(running({ stage: "compact", stage_state: "exit" })), "waiting for next turn · 0s");
  assert.equal(liveActivityText(running({ stage: "wait_user", stage_state: "exit" })), "waiting to resume · 0s");
  assert.equal(liveActivityText(running({ stage: "future_stage", stage_state: "enter" })), "waiting — state unknown · 0s");
  assert.equal(liveActivityText(running({ stage: "future_stage", stage_state: "exit" })), "waiting — state unknown · 0s");
  assert.equal(liveActivityText({ run: { status: "idle" }, activity: {} }), "");
});

test("stream caret exists only beside unfinished prose that has started arriving", () => {
  assert.equal(showsStreamCaret({ type: "agent", text: "part", done: false }), true);
  assert.equal(showsStreamCaret({ type: "agent", reasoning: "thinking", done: false }), false);
  assert.equal(showsStreamCaret({ type: "agent", text: "done", done: true }), false);
  assert.equal(showsStreamCaret({ type: "tool", text: "output", done: false }), false);
});

test("every live status has elapsed time and never invents zero tokens 2qf", () => {
  const now = 66_000;
  assert.equal(liveActivityText(running({ started_at: 6_000, stage: "call_model", stage_state: "enter", progress: {}, stream: { started_at: 6_000 } }), now), "connecting · 1m 00s");
  assert.equal(liveActivityText(running({ started_at: 6_000, stage: "execute", stage_state: "enter", active_tool: "shell", tool_target: "dotnet test", tool_last_line: "Passed 41 tests" }), now), "running shell dotnet test · Passed 41 tests · 1m 00s");
  assert.equal(liveActivityText(running({ started_at: 6_000, stage: "execute", stage_state: "enter", active_tool: "delegate", delegate: { status: "running", stage: "execute", tool: "read_file", target: "src/main.go", turn: 3 } }), now), "delegate — running read_file src/main.go · turn 3 · 1m 00s");
  for (const activity of [
    { started_at: 1, stage: "assemble", stage_state: "enter" },
    { started_at: 1, stage: "call_model", stage_state: "enter", progress: {}, stream: {} },
    { started_at: 1, stage: "compact", stage_state: "enter" },
  ]) {
    const text = liveActivityText(running(activity), now);
    assert.ok(text.length > 0 && /\d+(?:m\d\d)?s$/.test(text), text);
    assert.doesNotMatch(text, /0 tokens/);
  }
});

test("elapsed time restarts for the current state 2st", () => {
	const now = 21_000;
	assert.equal(liveActivityText(running({ started_at: 1_000, state_started_at: 16_000, stage: "execute", stage_state: "enter", active_tool: "shell" }), now), "running shell · 5s");
	assert.equal(liveActivityText({ run: { status: "queued" }, activity: { started_at: 1_000, state_started_at: 21_000 } }, now), "queued — waiting for a model slot · 0s");
	assert.equal(liveActivityText({ ...running({ started_at: 1_000, state_started_at: 11_000 }), pending_approval: { event: { type: "approval.required", data: { name: "shell" } } } }, now), "waiting for you — command · 10s");
});

test("an accelerated replay of long waits stays truthful at every sampled second 2qf", () => {
  const phases = [
    [0, 82, { stage: "call_model", stage_state: "enter", progress: {}, stream: { started_at: 1_000 } }],
    [83, 282, { stage: "execute", stage_state: "enter", active_tool: "shell", tool_target: "dotnet test", tool_last_line: "running tests" }],
    [283, 690, { stage: "execute", stage_state: "enter", active_tool: "delegate", delegate: { status: "running", stage: "call_model", turn: 4 } }],
    [691, 737, { stage: "wait_user", stage_state: "enter" }],
  ];
  for (const [first, last, phase] of phases) for (let second = first; second <= last; second++) {
    const text = liveActivityText(running({ ...phase, started_at: 1_000 }), 1_000 + second * 1000);
    assert.ok(text && /\d+(?:m\d\d)?s$/.test(text), `${second}: ${text}`);
    assert.doesNotMatch(text, /0 tokens/);
  }
});

test("a one-minute pause preserves the ten seconds already worked", () => {
  for (const [name, reason, kind] of [
    ["read_file.operator_override", "approval", "tool"],
    ["write_file", "approval", "tool"],
    ["ask", "answer", "question"],
    ["credential", "credential", "credential"],
  ]) {
    const paused = {
      run: { status: "paused", paused_for: reason },
      activity: { started_at: 1_000, state_started_at: 11_000, worked_ms: 10_000 },
      pending_approval: { event: { type: "approval.required", data: { name, kind } } },
    };
    assert.match(liveActivityText(paused, 11_000), / · 10s$/);
    assert.equal(liveActivityText(paused, 71_000), liveActivityText(paused, 11_000));
  }
});

// Item 34m: the waiting line names a pending card in plain words, never a raw name.
test("a pending card is named in plain words on the working line", async () => {
  const { pendingWords } = await import("./chat-activity.js");
  const pending = (data) => ({ run: { status: "paused", paused_for: "approval" }, activity: {}, pending_approval: { event: { type: "approval.required", data } } });
  assert.equal(liveActivityText(pending({ name: "shell.operator_override", args: { untrusted_operator_confirmation: true } }), Date.now(), "", false), "waiting for you — command confirmation");
  for (const [data, words] of [
    [{ name: "run.cycle", kind: "cycle" }, "loop check"], [{ name: "ask", kind: "question" }, "question"], [{ name: "credential", kind: "credential" }, "credential"],
    [{ name: "read_file.operator_override", args: { outside_folder_card: true } }, "folder access"], [{ name: "write_file.operator_override" }, "run as you"],
    [{ name: "shell.operator_command" }, "run as you"], [{ name: "delegate connection" }, "helper connection"], [{ name: "shell" }, "command"],
    [{ name: "write_file" }, "file change"], [{ name: "call_service" }, "service call"], [{ name: "cronjob" }, "scheduled job"], [{}, "approval"],
  ]) assert.equal(pendingWords(data), words);
  for (const raw of ["operator_override", "run.cycle", "delegate connection", "_"]) {
    assert.doesNotMatch(liveActivityText(pending({ name: raw }), Date.now(), "", false), /operator_override|run\.cycle|_/);
  }
});

// Item 34v: every registered tool has plain words on the waiting line; none is printed raw.
test("the waiting line names every registered tool in plain words", async () => {
  const { readFileSync } = await import("node:fs");
  const { pendingWords } = await import("./chat-activity.js");
  const source = readFileSync(new URL("../../internal/config/types.go", import.meta.url), "utf8");
  const listed = /return \[\]string\{("read_file"[^}]*)\}/.exec(source);
  assert.ok(listed, "the registered tool list was read from internal/config/types.go");
  const names = [...listed[1].matchAll(/"([a-z_]+)"/g)].map((match) => match[1]);
  assert.ok(names.length >= 19, `${names.length} tools`);
  for (const name of [...names, "visualization"]) {
    const words = pendingWords({ name });
    assert.notEqual(words, name.includes("_") ? name : `__${name}`, name);
    assert.doesNotMatch(words, /_/, `${name} -> ${words}`);
    assert.notEqual(words, "approval", `${name} has no plain words`);
  }
  for (const [name, words] of [["cronjob", "scheduled job"], ["code", "code navigation"], ["image", "image"], ["todo", "task list"], ["process", "process"], ["remember", "saving a memory"]]) {
    assert.equal(pendingWords({ name }), words);
  }
});

// item 351 check 7: an echo of the recovery record never shows while a reply streams.
test("a streaming reply stops where an echo of the recovery record begins", () => {
  const go = readFileSync(new URL("../../internal/events/event.go", import.meta.url), "utf8");
  assert.ok(go.includes(`const RecoveryNoteHeader = "${RECOVERY_NOTE_HEADER}"`), "the header matches the harness word for word");
  const answer = "The file is saved.";
  const live = text => streamingAnswerText({ type: "agent", done: false, text });
  assert.equal(live(answer), answer);
  assert.equal(live(answer + "\n\n" + RECOVERY_NOTE_HEADER + "\n{\"version\":1"), answer);
  assert.equal(live(answer + "\n\nRecorded run reco"), answer, "the header's first words are held back as they arrive");
  assert.equal(live(answer + " Recorded"), answer + " Recorded", "a word alone is not held");
  const done = { type: "agent", done: true, text: answer + " " + RECOVERY_NOTE_HEADER };
  assert.equal(streamingAnswerText(done), done.text, "a finished reply is the harness's to strip");
});
