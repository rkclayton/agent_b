import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdir, mkdtemp, readdir, readFile, writeFile } from "node:fs/promises";
import { test } from "node:test";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { assessRun, caseEnding, drivenStepPlan, proofCases, stubConnection, stubOptions, stubStepMs, stubWindow, journalMessages, notRun, prepareCase, recallAnswer, stepAllowance, waitForStep, measuredStepMaximum, proofPlan, proofSelection, retainJournals, runEnding, sourceHash, startupFailure, startupWaitMs, uniqueEvents, verifyRun } from "../tools/compaction-proof.mjs";

test("proof selects the assigned model and keeps the source profile intact", () => {
  const machine = { connections: [{ id: "main", model: "first", models: [
    { model: "first", context: { n_ctx: 32000 } }, { model: "second", context: { n_ctx: 64000 } },
  ] }, { id: "other", model: "other", context: { n_ctx: 16000 } }] };
  const modern = { agents: [{ name: "Agent_B", b: "other", model_assignment: { connection_id: "main", model: "second" } }] };
  const selected = proofSelection(machine, modern);
  assert.equal(selected.agentID, "agent_b");
  assert.deepEqual(selected.agent.model_assignment, { connection_id: "main" });
  assert.equal(selected.connection.model, "second");
  assert.equal(selected.record.window, 64000);
  assert.equal(machine.connections[0].model, "first");
  assert.equal(modern.agents[0].model_assignment.model, "second");
  assert.equal(stubConnection(machine, modern).connections[0].models[0].context.n_ctx, stubWindow);
  assert.throws(() => proofSelection(machine, { agents: [{ name: "agent_b", b: "other", model_assignment: { connection_id: "" } }] }), /agent connection is unavailable/);
  assert.equal(proofSelection(machine, { agents: [{ name: "agent_b", b: "other" }] }).record.window, 16000);
  assert.equal(proofSelection(machine, { agents: [{ name: "agent_b", model: "second" }] }).record.window, 64000);
});
import { removeTreeWithinAllowedRoots } from "../tools/removal-guard.mjs";
import { promptTokens, startStubModel, stubHandOff, stubTurn } from "../tools/stub-model.mjs";
import { recordRefusal } from "../tools/tag-release.mjs";

const task = "Read every numbered text file in this folder in filename order. After each read, append that file's first line to notes.md. Finish by saying how many numbered files there were.";
const budget = (seq, usedEst, usedMeasured = usedEst) => ({ seq, type: "budget", data: { used_est: usedEst, used_measured: usedMeasured, ceiling: 1000, categories: { system: 100 } } });
const response = (seq, promptTokens) => ({ seq, type: "model.response", data: { usage: { prompt_tokens: promptTokens } } });
const request = (seq, content = task) => ({ seq, type: "model.request", body: { messages: [{ role: "user", content }] } });
const stopped = (seq) => ({ seq, type: "run.stopped", data: { reason: "done" } });
// A session-message fixture as the journal carries it: appended before the compaction they follow.
const withJournal = (events, messages) => [...messages.get(2).map((message, index) => ({ seq: 1 + (index + 1) / 100, type: "message.appended", data: { message } })), ...events].sort((a, b) => a.seq - b.seq);
const good = [budget(1, 950), { seq: 2, type: "compaction" }, request(3), response(4, 400), budget(5, 400), stopped(6)];

test("the proof accepts a more-than-half real-count drop with the task retained", () => {
  assert.equal(verifyRun("fixture", good, task, "0001\n", 1, 1).compactions.length, 1);
});

test("a completed run can compact below the hard line and the next request has room", () => {
  const compact = { seq: 2, type: "compaction", data: { trigger: "run_end", before: 700, after: 420 } };
  const events = [budget(1, 800), request(1.5), response(1.7, 800), compact, stopped(3), request(4), response(5, 650), stopped(6)];
  const check = () => assessRun("resume", events, task, "0001", 1, 1).conditions;
  assert.ok(check().every((condition) => condition.pass));
  events[4] = { ...stopped(3), data: { reason: "cancelled" } };
  assert.equal(check()[0].pass, false);
  events[4] = stopped(3);
  events[6] = response(5, 1000);
  assert.equal(check()[1].pass, false);
});

test("assembly accounting names a crossing with no compaction 2w3", () => {
  const checked = assessRun("crossing", [budget(1, 950), request(2), response(3, 950), stopped(4)], task, "0001\n", 1, 1);
  assert.deepEqual(checked.rows.map(({ turn, prompt, line, crossed, ran }) => ({ turn, prompt, line, crossed, compactions: ran.length })), [
    { turn: 1, prompt: 950, line: 910, crossed: true, compactions: 0 }
  ]);
  assert.equal(checked.conditions[0].message, "turn 1 crossed line 910 with prompt 950 but saw 0 compactions");
});

test("assembly accounting names a compaction below the line 2w3", () => {
  const checked = assessRun("below", [budget(1, 800), { seq: 2, type: "compaction" }, request(3), response(4, 300), stopped(5)], task, "0001\n", 1, 1);
  assert.equal(checked.conditions[0].message, "turn 1 compacted below line 910 with prompt 800");
});

test("assembly accounting names a zero-percent cut 2w3", () => {
  const checked = assessRun("zero", [budget(1, 950), { seq: 2, type: "compaction" }, request(3), response(4, 950), stopped(5)], task, "0001\n", 1, 1);
  assert.equal(checked.conditions[1].message, "turn 1 compaction changed changeable prompt by 0.0% (850 to 850)");
});

test("assembly accounting reads the response after the post-compaction budget 2w4", () => {
  const checked = assessRun("delayed", [budget(1, 950), { seq: 2, type: "compaction" }, budget(3, 400), request(4), response(5, 400), stopped(6)], task, "0001\n", 1, 1);
  assert.equal(checked.conditions[1].pass, true);
  assert.equal(checked.result.compactions[0].after, 400);
});

test("assembly accounting names a missing task and its event sequence 2w3", () => {
  const checked = assessRun("missing", [budget(1, 950), { seq: 2, type: "compaction" }, request(3, "continue"), response(4, 400), stopped(5)], task, "0001\n", 1, 1);
  assert.equal(checked.conditions[4].message, "task absent after compaction seq 2; ids=");
});

test("a driven case crosses twice and compacts twice 2w4", () => {
  const answered = (seq) => ({ ...response(seq, 400), data: { ...response(seq, 400).data, content: "answered" } });
  const twice = [budget(1, 950), { seq: 2, type: "compaction" }, request(3), answered(4), budget(5, 400), budget(6, 950), { seq: 7, type: "compaction" }, request(8), answered(9), budget(10, 400), stopped(11)];
  assert.equal(verifyRun("fresh", twice, task, "", 0, 2, true).compactions.length, 2);
  assert.deepEqual(drivenStepPlan(24576, 2666, 3), { tokens: 2050, firstCrossing: 10, maximum: 32 });
  assert.equal(measuredStepMaximum({ tokens: 100, firstCrossing: 10 }, 3, 850, 300), 30);
});

test("condition 5 reads the whole message list rebuilt from the journal, not the newest 50 2wf", () => {
  const appended = (seq, id, role, content, category = "") => ({ seq, type: "message.appended", data: { message: { id, role, content, category } } });
  const journal = [appended(1, "m-0", "user", task)];
  for (let index = 1; index <= 64; index++) journal.push(appended(index + 1, `m-${index}`, index % 2 ? "assistant" : "tool", `step ${index}`));
  journal.push(budget(70, 950), { seq: 71, type: "compaction", data: { kind: "fresh", affected_ids: ["m-1", "m-2", "m-3"], summary_message_id: "h-1" } }, appended(72, "h-1", "harness", "DONE:\nwork so far", "summary"), { seq: 73, type: "message.removed", data: { id: "m-4" } });
  const screen = journal.filter((one) => one.type === "message.appended").slice(-50).map((one) => one.data.message);
  const tail = [{ seq: 74, type: "model.request", body: { messages: screen } }, response(75, 400), budget(76, 400), stopped(77)];
  const rebuilt = assessRun("rebuilt", [...journal, ...tail], task, "0001\n", 1, 1);
  assert.equal(rebuilt.conditions[4].pass, true);
  const legacy = journal.map(one => one.data?.message?.id === "h-1" ? { ...one, data: { message: { ...one.data.message, content: "Fresh-context hand-off:\nwork so far" } } } : one);
  assert.match(assessRun("old notice", [...legacy, ...tail], task, "0001\n", 1, 1).conditions[4].message, /compaction notice reached model context/);
  assert.deepEqual({ role: rebuilt.taskLocations[0].role, position: rebuilt.taskLocations[0].position, count: rebuilt.taskLocations[0].ids.length }, { role: "user", position: 2, count: 62 });
  const fifty = assessRun("screen", [budget(70, 950), { seq: 71, type: "compaction", data: { kind: "fresh", affected_ids: [] } }, ...tail], task, "0001\n", 1, 1);
  assert.equal(fifty.conditions[4].pass, false);
});

test("a driven empty post-compaction reply is attributed to the model but is not an answer 2w8", () => {
  const checked = assessRun("fresh", good, task, "", 0, 1, false, "", true);
  assert.equal(checked.conditions[3].pass, false);
  assert.equal(checked.replies[0].reading, "MODEL");
});

test("a driven missing task still names the request sequence 2w4", () => {
  const events = good.map((one) => one.type === "model.request" ? request(one.seq, "filler only") : one.type === "model.response" ? { ...one, data: { ...one.data, content: "answered" } } : one);
  assert.equal(assessRun("fresh", events, task, "", 0, 1, false, "", true).conditions[4].message, "task absent after compaction seq 2; ids=");
});

test("session messages decide task retention after compaction 2w5", () => {
  const compact = { seq: 2, type: "compaction", data: { affected_ids: ["old"], summary_message_id: "handoff" } };
  const events = [budget(1, 950), compact, response(4, 400), budget(5, 400), stopped(6)];
  const handoff = { id: "handoff", role: "user", content: task, tokens: 40 };
  const kept = { id: "kept", role: "assistant", content: "working" };
  const present = assessRun("fresh", withJournal(events, new Map([[2, [handoff, kept]]])), task, "", 0, 1, false, "", true);
  assert.equal(present.conditions[4].pass, true);
  assert.deepEqual(present.taskLocations[0], { compact: 2, role: "user", id: "handoff", position: 1, affected: false, ids: ["handoff", "kept"] });
  const absent = assessRun("fresh", withJournal(events, new Map([[2, [kept]]])), task, "", 0, 1, false, "", true);
  assert.equal(absent.conditions[4].pass, false);
  assert.match(absent.conditions[4].message, /absent.*kept/);
});

test("post-compaction empty replies distinguish model from malformed request 2w5", () => {
  const compact = { seq: 2, type: "compaction", data: { summary_message_id: "handoff" } };
  const reasoning = { ...response(4, 400), data: { ...response(4, 400).data, content: "", finish_reason: "stop", reasoning_tokens: 7, usage: { prompt_tokens: 400, completion_tokens: 9 } } };
  const events = [budget(1, 950), compact, reasoning, budget(5, 400), stopped(6)];
  const model = assessRun("fresh", withJournal(events, new Map([[2, [{ id: "handoff", role: "user", content: task, tokens: 40 }]]])), task, "", 0, 1, false, "", true);
  assert.equal(model.replies[0].reading, "MODEL");
  assert.equal(model.conditions[3].pass, false);
  const answered = events.map((one) => one.type === "model.response" ? { ...one, data: { ...one.data, content: "answered" } } : one);
  const malformed = assessRun("fresh", withJournal(answered, new Map([[2, [{ id: "orphan", role: "tool", content: "result", tool_call_id: "missing" }]]])), task, "", 0, 1, false, "", true);
  assert.equal(malformed.replies[0].reading, "HARNESS");
  assert.equal(malformed.conditions[3].pass, true);
});

test("a post-compaction tool call is an answer and an actually empty response is not 2w8", () => {
  const compact = { seq: 2, type: "compaction", data: { summary_message_id: "handoff" } };
  const messages = new Map([[2, [{ id: "handoff", role: "user", content: task, tokens: 40 }]]]);
  const toolCall = { ...response(4, 400), data: { ...response(4, 400).data, content: "", finish_reason: "tool_calls", tool_calls: [{ id: "call", name: "read_file", arguments: "{}" }] } };
  const answered = assessRun("fresh", withJournal([budget(1, 950), compact, toolCall, budget(5, 400), stopped(6)], messages), task, "", 0, 1, false, "", true);
  assert.equal(answered.conditions[3].pass, true);
  const empty = assessRun("fresh", withJournal([budget(1, 950), compact, response(4, 400), budget(5, 400), stopped(6)], messages), task, "", 0, 1, false, "", true);
  assert.equal(empty.conditions[3].pass, false);
});

test("reply-empty terminal reasons fail the post-compaction answer condition 2w8", () => {
  const compact = { seq: 2, type: "compaction", data: { summary_message_id: "handoff" } };
  const answered = { ...response(4, 400), data: { ...response(4, 400).data, content: "answered" } };
  const ended = { seq: 6, type: "run.stopped", data: { reason: "reply_empty_reasoning_shown" } };
  const messages = new Map([[2, [{ id: "handoff", role: "user", content: task, tokens: 40 }]]]);
  assert.equal(assessRun("fresh", withJournal([budget(1, 950), compact, answered, budget(5, 400), ended], messages), task, "", 0, 1, false, "", true).conditions[3].pass, false);
});

test("the two negative controls fail on no compaction and missing notes", () => {
  assert.throws(() => verifyRun("off", good.filter((one) => one.type !== "compaction"), task, "0001\n", 1, 1), /crossed line 910.*0 compactions/);
  assert.throws(() => verifyRun("empty hand-off", good, task, "", 1, 1), /notes\.md/);
  assert.throws(() => verifyRun("unreachable", good.map((one) => one.type === "run.stopped" ? { ...one, data: { reason: "model_unreachable" } } : one), task, "0001\n", 1, 1), /run ended model_unreachable/);
});

test("scored-run journals are retained with connection redactions 2w3", async () => {
  const root = await mkdtemp(join(tmpdir(), "agentb-compaction-journal-")), evidence = join(root, "evidence");
  try {
    await mkdir(join(root, "data", "logs"), { recursive: true });
    await writeFile(join(root, "data", "logs", "run.jsonl"), '{"address":"private-host"}\n');
    await writeFile(join(root, "data", "logs", "ignored.txt"), "private-host\n");
    await retainJournals(join(root, "data"), evidence, "fresh", ["private-host"]);
    assert.equal(await readFile(join(evidence, "fresh", "logs", "run.jsonl"), "utf8"), '{"address":"<connection>"}\n');
  } finally { removeTreeWithinAllowedRoots(root, [tmpdir()], "compaction journal test cleanup"); }
});

test("the same event retained in two journals is one proof event 2w3", () => {
  const event = { session_id: "proof", run_id: "run", seq: 7, type: "compaction" };
  assert.deepEqual(uniqueEvents([event, structuredClone(event)]), [event]);
});

test("the proof uses the measured start allowance and the active agent model 2ur", () => {
  assert.equal(startupWaitMs, 8036);
  const selected = proofSelection({ connections: [{ id: "main", model: "chosen", models: [{ model: "chosen", context: { n_ctx: 200000 } }] }] }, { agents: [{ name: "agent_b", b: "main", c: "other" }] });
  assert.deepEqual(selected.record, { connection: "active profile agent_b role b", model: "chosen", window: 200000 });
  assert.equal(selected.agent.c, "");
  assert.equal(startupFailure(startupWaitMs, "agents[0].c: invalid"), "candidate page did not answer after 8.036 seconds; last log: agents[0].c: invalid");
});

test("every proof run uses the installed model window and one scaled workload 2vr", () => {
  const machine = { connections: [{ id: "main", model: "chosen", models: [{ model: "chosen", context: { n_ctx: 32768, reserve_output: 8192 } }] }] };
  const profile = { agents: [{ name: "agent_b", b: "main" }] };
  const plan = proofPlan(machine, profile);
  assert.equal(plan.window, 32768);
  assert.ok(plan.runs.every((run) => run.window <= plan.window));
  assert.deepEqual(plan.runs.map((run) => run.files), [120, 120, 120, 120, 40, 40, 4]);
  assert.deepEqual(plan.runs.map((run) => run.name).slice(-2), ["needs-recall", "prune+summary"]);
});

test("a stalled or turnless trace names its ending 2vr", () => {
  const repeated = [budget(1, 500), budget(2, 500)];
  assert.match(runEnding(repeated, new Error("fresh completion timed out after measured allowance")), /^expired allowance:/);
  assert.equal(runEnding([{ seq: 1, type: "run.stopped", data: { reason: "model_unreachable" } }]), "terminal event: run.stopped model_unreachable");
});

test("the tracked source hash excludes tests and is stable", async () => {
  assert.match(await sourceHash(), /^[0-9a-f]{64}$/);
});

test("the release gate skips an equal hash and refuses an unreachable changed source", async () => {
  const root = await mkdtemp(join(tmpdir(), "agentb-compaction-gate-"));
  try {
    await mkdir(join(root, "internal", "context"), { recursive: true }); await mkdir(join(root, "tests"));
    const source = join(root, "internal", "context", "one.go"), record = join(root, "tests", "compaction-proof.json");
    await writeFile(source, "package contextmgr\n"); await writeFile(record, JSON.stringify({ source_hash: await sourceHash(root) }));
    const equal = spawnSync(process.execPath, [resolve("tools/compaction-proof.mjs"), "--mode", "gate", "--source", root, "--record", record], { encoding: "utf8", windowsHide: true });
    assert.equal(equal.status, 0); assert.match(equal.stdout, /source unchanged/);
    await writeFile(source, "package contextmgr\n ");
    const raw = join(root, "evidence", "gate.txt");
    const changed = spawnSync(process.execPath, [resolve("tools/compaction-proof.mjs"), "--mode", "gate", "--source", root, "--record", record, "--raw-output", raw], { encoding: "utf8", windowsHide: true });
    assert.equal(changed.status, 1); assert.match(changed.stderr, /^BUILT, NOT RELEASED: compaction is not proved: model unreachable/m);
    assert.equal(await readFile(raw, "utf8"), changed.stderr);
  } finally { removeTreeWithinAllowedRoots(root, [tmpdir()], "compaction gate test cleanup"); }
});

test("each turn says whether it called recall, and the result counts recall after compaction 2wd", () => {
  const events = [budget(1, 950), { seq: 2, type: "compaction", run_id: "r1", data: { kind: "prune" } }, request(3), response(4, 400), { seq: 5, type: "tool.call", run_id: "r1", data: { name: "recall" } }, budget(6, 420), stopped(7)];
  const checked = assessRun("recall", events, task, "0001\n", 1, 1);
  assert.deepEqual(checked.rows.map((row) => row.recall), [true]);
  assert.deepEqual({ kinds: checked.result.kinds, followed: checked.result.compactions_followed_by_recall }, { kinds: ["prune"], followed: 1 });
});

test("a prune stubs its results in the rebuilt list and prune+fresh removes them 2we", () => {
  const appended = (seq, id, role, content, category = "") => ({ seq, type: "message.appended", data: { message: { id, role, content, category, name: "read_file", tokens: 300 } } });
  const journal = [appended(1, "u", "user", task), appended(2, "r", "tool", "old body", "files")];
  const pruned = journalMessages([...journal, { seq: 3, type: "compaction", data: { kind: "prune", affected_ids: ["r"], summary_message_id: "h" } }, appended(4, "h", "harness", "Compacted: 1 results, 300 tokens removed; nothing summarized", "summary"), request(5)], { seq: 3 });
  assert.deepEqual(pruned.map((one) => [one.id, one.content]), [["h", "Compacted: 1 results, 300 tokens removed; nothing summarized"], ["u", task], ["r", "[read_file result removed at compaction, 300 tokens; recall reads it]"]]);
  const both = journalMessages([...journal, { seq: 3, type: "compaction", data: { kind: "prune+fresh", affected_ids: ["r"], summary_message_id: "h" } }, appended(4, "h", "harness", "Fresh-context hand-off:\nwork", "summary"), request(5)], { seq: 3 });
  assert.deepEqual(both.map((one) => one.id), ["h", "u"]);
});

test("a lowered line is read from the seq it changed at 2we", () => {
  const events = [budget(1, 800), request(2), response(3, 800), budget(4, 820), { seq: 5, type: "compaction", data: { kind: "prune+fresh" } }, request(6), response(7, 300), budget(8, 300), stopped(9)];
  const checked = assessRun("lowered", events, task, "", 0, 1, false, "", true, { lowered: { seq: 3, pct: .25 } });
  assert.deepEqual(checked.rows.map(({ line, crossed }) => [line, crossed]), [[910, false], [325, true]]);
  assert.equal(checked.conditions[0].pass, true);
});

test("the needs-recall turn reports recall, the reply and the hand-off, and passes on either path 2wd", () => {
  const appended = (seq, id, content, category = "") => ({ seq, type: "message.appended", data: { message: { id, role: category ? "harness" : "user", content, category } } });
  const base = [appended(1, "p", "port 47113"), budget(2, 950), { seq: 3, type: "compaction", data: { kind: "fresh", affected_ids: ["p"], summary_message_id: "h" } }, appended(4, "h", "Fresh-context hand-off:\nNEXT: none", "summary"), request(5), response(6, 300), stopped(7)];
  const asked = [{ seq: 9, type: "model.request" }, { seq: 10, type: "tool.call", data: { name: "recall" } }, { seq: 11, type: "model.response", data: { content: "47113" } }, stopped(12)];
  assert.deepEqual(recallAnswer([...base, ...asked], 8, "47113"), { request: 9, recall: true, correct: true, handoff: false, in_context: false, pass: true });
  const guessed = [{ seq: 9, type: "model.request" }, { seq: 11, type: "model.response", data: { content: "I do not know" } }, stopped(12)];
  assert.equal(recallAnswer([...base, ...guessed], 8, "47113").pass, false);
  const checked = assessRun("needs-recall", [...base, ...guessed], task, "", 0, 1, false, "", true, { ask: { marker: 8, detail: "47113" } });
  assert.deepEqual([checked.conditions.at(-1).condition, checked.conditions.at(-1).pass], [6, false]);
});

test("a step's allowance is three times the longest completed step, between 600 and 1800 seconds", () => {
  assert.deepEqual([stepAllowance(0), stepAllowance(10000), stepAllowance(400000), stepAllowance(1000000)], [1800000, 600000, 1200000, 1800000]);
});

test("a step over its allowance is not run, names the step, and keeps timing for the next case", async () => {
  const timing = {};
  await assert.rejects(waitForStep(async () => [], () => false, { step: 4, allowanceMs: 60, timing }), (error) => error.notRun === "not run — step 4 exceeded 0.06 s");
  assert.equal(timing.longestStepMs, undefined);
  await waitForStep(async () => [{ seq: 1 }], () => true, { step: 1, allowanceMs: 1000, timing, units: 2, counts: true });
  assert.ok(timing.longestStepMs >= 0);
  const row = notRun("typed-continue", "not run — step 4 exceeded 900 s");
  assert.deepEqual([row.run, row.not_run, row.conditions[0].pass, row.conditions[0].message], ["typed-continue", "not run — step 4 exceeded 900 s", false, "not run — step 4 exceeded 900 s"]);
});

test("a case plants its numbered files in the chat's own folder and reads notes.md there 2wh", async () => {
  const root = await mkdtemp(join(tmpdir(), "agentb-proof-case-")), chat = join(root, "chats", "chat"), workspace = join(root, "workspace");
  await mkdir(chat, { recursive: true }); await mkdir(workspace, { recursive: true });
  try {
    const planted = await prepareCase({ session: { workspace: chat } }, 3);
    assert.equal(planted.folder, chat);
    assert.equal(planted.notes, join(chat, "notes.md"));
    assert.deepEqual((await readdir(chat)).sort(), ["0001.txt", "0002.txt", "0003.txt"]);
    assert.deepEqual(await readdir(workspace), []);
    assert.match(await readFile(join(chat, "0002.txt"), "utf8"), /^0002\n/);
    await assert.rejects(prepareCase({ session: {} }, 1), /chat folder/);
  } finally { removeTreeWithinAllowedRoots(root, [tmpdir()], "proof case test cleanup"); }
});

test("a run's closing budget with no request after it is not a turn and is not scored 2wh", () => {
  const ending = [budget(1, 500), request(2), response(3, 500), budget(4, 950), stopped(5)];
  const closing = assessRun("closing", ending, task, "", 0, 0, false, "", true);
  assert.deepEqual([closing.conditions[0].pass, closing.rows.length, closing.result.excluded_budget_rows], [true, 1, 1]);
  const asked = assessRun("asked", [...ending.slice(0, 4), request(4.5), response(4.6, 950), stopped(5)], task, "", 0, 0, false, "", true);
  assert.deepEqual([asked.conditions[0].pass, asked.rows.length, asked.result.excluded_budget_rows], [false, 2, 0]);
});

test("only a whole driven user message counts as a completed step 2wh", async () => {
  const timing = {};
  await waitForStep(async () => [{ seq: 1 }], () => true, { step: 1, allowanceMs: 1000, timing });
  assert.equal(timing.longestStepMs, undefined, "a partial wait is not a step");
  await waitForStep(async () => [{ seq: 1 }], () => true, { step: 1, allowanceMs: 1000, timing, counts: true });
  assert.ok(timing.longestStepMs >= 0);
});

test("a budget published between runs is not a turn and is not scored 2wi", () => {
  const started = (seq) => ({ seq, type: "run.started" });
  const between = [started(0.5), budget(1, 500), request(2), response(3, 500), stopped(4), budget(5, 950), started(6), budget(7, 950), { seq: 8, type: "compaction" }, request(9), response(10, 300), budget(11, 300), request(12), response(13, 300), stopped(14)];
  const checked = assessRun("between", between, task, "", 0, 1, false, "", true);
  assert.deepEqual([checked.conditions[0].pass, checked.rows.length, checked.result.excluded_budget_rows], [true, 3, 1]);
});

test("the stand-in reads after each user message, answers in prose, and writes the hand-off 2wi", () => {
  const state = {}, user = { role: "user", content: "go" }, result = { role: "tool", content: "x" };
  const one = stubTurn({ stream: true, messages: [user] }, state, { calls: [2] });
  assert.equal(JSON.parse(one.tool_call.function.arguments).path, "0001.txt");
  assert.equal(JSON.parse(stubTurn({ stream: true, messages: [user, result] }, state, { calls: [2] }).tool_call.function.arguments).path, "0002.txt");
  assert.match(stubTurn({ stream: true, messages: [user, result, result] }, state, { calls: [2] }).content, /^Read 2 numbered files so far\./);
  assert.equal(JSON.parse(stubTurn({ stream: true, messages: [user] }, state, { calls: [2] }).tool_call.function.arguments).path, "0003.txt", "no path repeats");
  assert.equal(stubTurn({ stream: false, messages: [{ role: "user", content: "Write a compact hand-off using exactly these headings:\nDONE:" }] }, state).content, stubHandOff);
  assert.equal(promptTokens({ messages: [{ role: "user", content: "x".repeat(36) }] }), 15, "4 a message, 10 for 36 characters, 1 for an empty tool list");
});

test("background capacity probes leave the scripted chat and file sequence intact", () => {
  const state = {};
  const options = { calls: [2, 1] };
  const probe = {
    stream: true,
    messages: [{ role: "user", content: "List the numbers one through eight, with spaces." }],
  };
  const user = { role: "user", content: "Read the numbered files." };
  const result = { role: "tool", content: "fixture file" };
  const read = (messages) => JSON.parse(stubTurn({ stream: true, messages }, state, options).tool_call.function.arguments).path;

  assert.deepEqual(stubTurn(probe, state, options), { content: "1 2 3 4 5 6 7 8" });
  assert.deepEqual(state, {});
  assert.equal(read([user]), "0001.txt");
  assert.deepEqual(stubTurn(probe, state, options), { content: "1 2 3 4 5 6 7 8" });
  assert.equal(read([user, result]), "0002.txt");
  assert.equal(read([user]), "0003.txt");
  assert.equal(state.users, 2);
});

test("the stand-in serves a streamed turn with usage and a plain hand-off 2wi", async () => {
  const model = await startStubModel({ calls: [1] });
  try {
    const post = (body) => fetch(`${model.url}/v1/chat/completions`, { method: "POST", body: JSON.stringify(body) });
    const streamed = await (await post({ stream: true, messages: [{ role: "user", content: "go" }] })).text();
    assert.match(streamed, /"tool_calls":\[\{"index":0,"id":"call_1"/); assert.match(streamed, /"finish_reason":"tool_calls"/); assert.match(streamed, /"usage":\{"prompt_tokens":\d+/); assert.match(streamed, /data: \[DONE\]\n\n$/);
    const plain = await (await post({ stream: false, messages: [{ role: "user", content: "Write a compact hand-off" }] })).json();
    assert.equal(plain.choices[0].message.content, stubHandOff);
    assert.equal((await fetch(`${model.url}/props`)).status, 404);
  } finally { await model.close(); }
});

test("the gate runs the five stand-in cases; --real adds full; needs-recall runs only when named 2wi", () => {
  const machine = { connections: [{ id: "main", model: "chosen", base_url: "http://elsewhere", credential: "c1", models: [{ model: "chosen", reasoning: { enabled: true }, context: { n_ctx: 262144, reserve_output: 10240 }, capabilities: { server: "llama.cpp", tokenize: true } }] }] };
  const profile = { agents: [{ name: "agent_b", b: "main" }] };
  const stubbed = stubConnection(machine, profile, "http://127.0.0.1:1"), connection = stubbed.connections[0];
  assert.deepEqual([connection.base_url, connection.credential, connection.models[0].context.n_ctx, connection.models[0].capabilities.tokenize, connection.models[0].reasoning.enabled], ["http://127.0.0.1:1", undefined, stubWindow, false, false]);
  assert.equal(machine.connections[0].credential, "c1", "the installed connection is not changed");
  assert.equal(stubWindow - 10240, 24576, "the computed reserve preserves the fixture's original prompt room");
  assert.equal(connection.models[0].context.reserve_output, undefined, "the fixture does not supply an ignored saved reserve");
  const plan = proofPlan(stubbed, profile);
  assert.deepEqual(proofCases(plan).map((run) => run.name), ["fresh", "typed-continue", "Continue", "queued-message", "prune+summary"]);
  assert.deepEqual(proofCases(plan, { real: true }).map((run) => run.name), ["fresh", "typed-continue", "Continue", "queued-message", "full", "prune+summary"]);
  assert.deepEqual(proofCases(plan, { only: "needs-recall" }).map((run) => run.name), ["needs-recall"]);
  assert.deepEqual(plan.runs.map((run) => stubOptions(run).calls), [[3], [129, 3], [129, 3], [12, 3], [3], [3], [5, 0]]);
  assert.equal(stubStepMs, 60000);
});

test("--real is a measurement: never the gate, and always with evidence 2wi", () => {
  const gate = spawnSync(process.execPath, [resolve("tools/compaction-proof.mjs"), "--real", "--mode", "gate", "--app", "x", "--evidence", "y", "--record", join(tmpdir(), "agentb-no-record.json")], { encoding: "utf8", windowsHide: true });
  assert.equal(gate.status, 1); assert.match(gate.stderr, /never the gate/);
  const bare = spawnSync(process.execPath, [resolve("tools/compaction-proof.mjs"), "--real", "--app", "x"], { encoding: "utf8", windowsHide: true });
  assert.equal(bare.status, 1); assert.match(bare.stderr, /--real needs --app and --evidence/);
});

test("the real-model proof is scheduled as a one-shot task outside 08:00-17:00 and removed 2wi", { skip: process.platform !== "win32" }, async () => {
  const root = await mkdtemp(join(tmpdir(), "agentb-real-schedule-")), name = `Agentb-real-proof-test-${process.pid}`, app = join(root, "Agent_b.exe");
  const ps = (...args) => spawnSync("pwsh", ["-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-File", resolve("tools/schedule-real-proof.ps1"), ...args], { encoding: "utf8", windowsHide: true });
  try {
    await writeFile(app, "");
    const daytime = ps("-At", "12:00", "-App", app, "-Evidence", join(root, "evidence"), "-Name", name);
    assert.notEqual(daytime.status, 0); assert.match(daytime.stdout + daytime.stderr, /never runs between 08:00 and 17:00/);
    const made = ps("-At", "23:59", "-App", app, "-Evidence", join(root, "evidence"), "-Name", name, "-Cases", "fresh");
    assert.equal(made.status, 0, made.stderr); assert.ok(made.stdout.includes(`REAL PROOF TASK: ${name} state=Ready start=`)); assert.match(made.stdout, / start=\d{4}-\d\d-\d\d 23:59 /);
    const listed = spawnSync("schtasks", ["/Query", "/TN", name, "/FO", "LIST"], { encoding: "utf8", windowsHide: true });
    assert.equal(listed.status, 0); assert.match(listed.stdout, new RegExp(name));
    assert.match(await readFile(join(root, "evidence", "real-proof.ps1"), "utf8"), /--real --app .* --evidence .*journals.* --only 'fresh'/);
  } finally {
    ps("-Remove", "-Name", name);
    assert.notEqual(spawnSync("schtasks", ["/Query", "/TN", name], { encoding: "utf8", windowsHide: true }).status, 0, "the test task is removed");
    removeTreeWithinAllowedRoots(root, [tmpdir()], "real schedule test cleanup");
  }
});

test("a tag is refused unless the committed record proves the tree's compaction source 2wj", () => {
  assert.match(recordRefusal(null, "a".repeat(64)), /no committed tests\/compaction-proof\.json/);
  assert.match(recordRefusal({ source_hash: "b".repeat(64) }, "a".repeat(64)), /proves bbbbbbbbbbbb, not aaaaaaaaaaaa/);
  assert.equal(recordRefusal({ source_hash: "a".repeat(64) }, "a".repeat(64)), "");
});

test("in --real a step past the cap is logged and the wait goes on to the case's allowance 2wj", async () => {
  const lines = [], started = Date.now();
  const values = await waitForStep(async () => Date.now() - started > 300 ? ["done"] : [], (one) => one.length, { label: "slow", step: 2, allowanceMs: 50, timing: {}, real: true, log: (line) => lines.push(line) });
  assert.deepEqual(values, ["done"]);
  assert.equal(lines.filter((line) => /^COMPACTION PROOF WAIT: slow step 2 over cap at \d+\.\d{3} s, continuing$/.test(line.trim())).length, 1);
  await assert.rejects(waitForStep(async () => [], () => false, { step: 3, allowanceMs: 20, timing: {}, real: true, caseDeadline: Date.now() + 120, log: () => {} }), (error) => /^not run — case exceeded its completion allowance at step 3/.test(error.notRun));
  await assert.rejects(waitForStep(async () => [], () => false, { step: 1, allowanceMs: 20, timing: {} }), (error) => /^not run — step 1 exceeded/.test(error.notRun), "the gate's cap still ends the case");
});

test("every case says how it ended before its table: done, not run, or a fault 2wj", () => {
  assert.equal(caseEnding(), "done");
  assert.equal(caseEnding(Object.assign(new Error("x"), { notRun: "not run — step 2 exceeded 9 s" })), "not run — step 2 exceeded 9 s");
  assert.equal(caseEnding(new Error("proof request 500")), "fault: proof request 500");
});
