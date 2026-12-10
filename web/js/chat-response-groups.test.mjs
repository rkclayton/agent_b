import assert from "node:assert/strict";
import test from "node:test";

import { classifyResponseBlocks, concreteToolLabel, finishedWorkKey, finishedWorkSentence, groupResponseRows, hasVisibleChatContent, isIdenticalSingleStepFold, isThinThought, lastActivityLabel, repeatedWorkRows, responseBlocks, responseHasOnlyThoughts, responseStepOutcome, responseSummary, responseSummarySentence, shortToolTarget, thinThoughtTokenLimit } from "./chat-response-groups.js";

const tool = (key, name, ok = true, ms = 1) => ({ type: "tool", key, name, args: {}, result: { ok, ms } });
const thought = (key, tokens, text = "") => ({ type: "agent", key, reasoning: "x", reasoningTokens: tokens, text, done: true, thinkingMS: 2 });

test("finished work names every tool kind and groups by its own target 303", () => {
  const kinds = {
    read_file: "read 2 files", list_dir: "looked around 2 times", search: "looked around 2 times",
    write_file: "created 2 files", edit_file: "changed 2 files", shell: "ran 2 commands", process: "ran 2 commands",
    remember: "remembered 2 things", recall: "recalled 2 things", fetch_url: "fetched 2 pages",
    web_search: "searched the web 2 times", run_script: "ran 2 scripts", call_service: "called 2 services",
    delegate: "delegated 2 tasks", code: "navigated code 2 times", image: "read 2 pictures", cronjob: "scheduled 2 jobs",
    chat_history: "looked back 2 times", todo: "listed tasks 2 times", ask: "asked you 2 questions", extra: "used extra 2 times",
  };
  for (const [name, phrase] of Object.entries(kinds)) {
    const a = tool("a", name), b = tool("b", name);
    assert.equal(finishedWorkKey(a), finishedWorkKey(b), name);
    assert.equal(finishedWorkSentence(responseSummary([thought("t", 12), a, b])), `${phrase}, thought for a moment`, name);
  }
  const keyFor = (name, args) => finishedWorkKey({ ...tool("fixture", name), args });
  assert.equal(keyFor("fetch_url", { url: "https://example.test/one" }), keyFor("fetch_url", { url: "https://example.test/two" }));
  assert.notEqual(keyFor("fetch_url", { url: "https://example.test" }), keyFor("fetch_url", { url: "https://other.example.test" }));
  assert.notEqual(keyFor("read_file", { path: "one/result.txt" }), keyFor("read_file", { path: "two/result.txt" }));
  assert.notEqual(keyFor("shell", { command: "git log -1" }), keyFor("shell", { command: "git log -2" }));
});

test("a live thought is never named as a finished step 2y9", () => {
  const live = { ...thought("live", 300), done: false };
  assert.equal(responseSummarySentence(responseSummary([live])), "");
  assert.equal(responseSummarySentence(responseSummary([tool("read", "read_file"), live])), "Read a file");
  assert.equal(responseSummarySentence(responseSummary([{ ...live, done: true }])), "Thought for a moment");
});

test("Chat ports adjacent grouping and absorbs only fixed-token thin thoughts", () => {
  assert.equal(isThinThought(thought("limit", thinThoughtTokenLimit)), true);
  assert.equal(isThinThought(thought("over", thinThoughtTokenLimit + 1)), false);
  const rows = groupResponseRows([
    tool("r1", "read_file"), thought("thin", 12), tool("r2", "read_file", false, 3),
    thought("long", 65), tool("r3", "read_file"), tool("s1", "shell"), tool("r4", "read_file"),
  ]);
  assert.deepEqual(rows.map((row) => row.kind || row.type), ["tool-group", "agent", "tool", "tool", "tool"]);
  assert.deepEqual(rows[0], {
    kind: "tool-group", key: "tool-group:r1", tool: "read_file", items: [tool("r1", "read_file"), thought("thin", 12), tool("r2", "read_file", false, 3)],
    calls: 2, thoughts: 1, failed: 1, duration: 6,
  });
});

test("collapsed turn arithmetic exposes failures and preserves every item", () => {
  const items = [thought("t1", 8), tool("a", "read_file", false, 7), { type: "notice", key: "n", event: { type: "run.aborted", data: {} } }, { type: "agent", key: "answer", text: "done", done: true }];
  assert.deepEqual(responseSummary(items), { tools: 1, thoughts: 1, answers: 1, failed: 1, duration: 9, actions: [{ kind: "thought", count: 1 }, { kind: "read_file", count: 1 }] });
  const expanded = groupResponseRows([tool("a", "read_file"), thought("t2", 4), tool("b", "read_file")])[0].items;
  assert.equal(expanded.length, 3);
  assert.deepEqual(expanded.map((item) => item.key), ["a", "t2", "b"]);
});

test("only an explicit failed tool result counts as a tool failure", () => {
  assert.equal(responseSummary([{ type: "tool", key: "bad", name: "read_file" }]).failed, 0);
  assert.equal(responseSummary([{ type: "notice", key: "bad-render", event: { type: "error", data: { where: "ui" } } }]).failed, 0);
  assert.equal(responseSummary([tool("failed", "read_file", false)]).failed, 1);
});

test("repeated work partitions successful actions by full target, turn and intervening steps", () => {
  const edit = (key, path = "first/cat-draw.ps1", run_id = "run-a", ok = true) => ({ ...tool(key, "edit_file", ok), run_id, args: { path } });
  const otherPath = "second/cat-draw.ps1";
  const notice = { type: "notice", key: "notice" };
  const rows = repeatedWorkRows([
    edit("a"), edit("b"), edit("c", otherPath), edit("d", otherPath), thought("thought", 1),
    edit("e", otherPath), edit("failure", otherPath, "run-a", false), edit("f", otherPath), notice,
    edit("g", otherPath), edit("h", otherPath, "run-b"), { ...edit("i", otherPath, "run-b"), name: "read_file" },
    tool("inline-a", "run_script"), tool("inline-b", "run_script"),
    { ...edit("pending", otherPath), result: undefined },
  ]);
  assert.deepEqual(rows.map(row => row.items?.map(item => item.key) ?? row.key), [
    ["a", "b"], ["c", "d"], "thought", "e", "failure", "f", "notice", "g", "h", "i", "inline-a", "inline-b", "pending",
  ]);
});

test("2ql recovered failures are retries and only a terminal failed group alarms", () => {
  const failed = tool("failed", "shell", false);
  const recovered = [failed, tool("retry", "shell", true)];
  assert.deepEqual(responseStepOutcome(recovered), { alarm: false, retried: 1 });
  assert.deepEqual(responseStepOutcome([failed], { movedPast: true }), { alarm: false, retried: 1 });
  assert.deepEqual(responseStepOutcome([failed]), { alarm: true, retried: 0 });
});

test("2ql collapsed tool rows use a short target and retain no full command", () => {
  assert.equal(shortToolTarget("shell", { command: "git stash pop --index and-everything-after" }), "git stash pop");
  assert.equal(shortToolTarget("read_file", { path: "C:\\work\\reports\\result.txt" }), "result.txt");
  assert.equal(shortToolTarget("fetch_url", { url: "https://docs.example.test/long/path?q=secret" }), "docs.example.test");
});

test("response blocks keep prose visible and assign only their following steps", () => {
  const items = [
    thought("leading", 8),
    { type: "agent", key: "first", text: "First prose", reasoning: "first thought", reasoningTokens: 3, done: true },
    tool("after-first", "read_file"),
    { type: "notice", key: "notice-first", event: { type: "compaction", data: {} } },
    { type: "agent", key: "second", text: "Second prose", reasoning: "second thought", reasoningTokens: 4, done: true },
    tool("after-second", "shell"),
  ];
  const blocks = responseBlocks(items);
  assert.deepEqual(blocks.map((block) => ({
    key: block.key,
    prose: block.prose?.text || "",
    steps: block.steps.map((item) => item.key),
  })), [
    // Item 2mu (a): a leading thought carries the same `thought:` key it will
    // carry once prose arrives, so the fold the operator opened survives the
    // switch between branches. Before this it was keyed "leading" here and
    // "thought:leading" there, and that change is what shut the fold.
    { key: "response-block:leading:leading", prose: "", steps: ["thought:leading"] },
    { key: "response-block:first", prose: "First prose", steps: ["thought:first", "after-first", "notice-first"] },
    { key: "response-block:second", prose: "Second prose", steps: ["thought:second", "after-second"] },
  ]);
  assert.equal(blocks[1].steps[0].text, "");
  assert.equal(blocks[1].steps[0].reasoning, "first thought");
});

test("2w2 classifies interstitial text from turn structure, never its words", () => {
  const turns = [];
  for (let index = 1; index <= 5; index++) {
    turns.push({ type: "agent", key: `sentence-${index}`, text: `Status ${index}`, done: true });
    turns.push(tool(`tool-${index}`, "read_file"));
  }
  turns.push({ type: "agent", key: "final", text: "let me verify is ordinary final prose", done: true });
  const classified = classifyResponseBlocks(responseBlocks(turns));
  assert.deepEqual(classified.filter((block) => block.interstitial).map((block) => block.prose.text), ["Status 1", "Status 2", "Status 3", "Status 4", "Status 5"]);
  assert.equal(classified.at(-1).interstitial, false);
  assert.equal(classified.at(-1).lastTurn, true);
});

test("tool-only responses create no empty prose region", () => {
  const items = [tool("only", "recall")];
  const blocks = responseBlocks(items);
  assert.equal(blocks.length, 1);
  assert.equal(blocks[0].prose, null);
  assert.deepEqual(blocks[0].steps.map((item) => item.key), ["only"]);
  assert.equal(isIdenticalSingleStepFold(items, blocks), true);
});

test("only agent reasoning and prose qualify for the direct thought layout", () => {
  assert.equal(responseHasOnlyThoughts([thought("one", 12, "answer")]), true);
  assert.equal(responseHasOnlyThoughts([thought("one", 12), { type: "agent", key: "answer", text: "done", done: true }]), true);
  assert.equal(responseHasOnlyThoughts([thought("one", 12), tool("call", "read_file")]), false);
  assert.equal(responseHasOnlyThoughts([]), false);
});

test("distinct response and step record sets keep both folds", () => {
  const items = [
    { type: "agent", key: "answer", text: "progress", reasoning: "why", reasoningTokens: 5, done: true },
    tool("after", "read_file"),
  ];
  const blocks = responseBlocks(items);
  assert.equal(isIdenticalSingleStepFold(items, blocks), false);
  assert.deepEqual(responseSummary(items), { tools: 1, thoughts: 1, answers: 1, failed: 0, duration: 1, actions: [{ kind: "thought", count: 1 }, { kind: "read_file", count: 1 }] });
  assert.deepEqual(responseSummary(blocks[0].steps), { tools: 1, thoughts: 1, answers: 0, failed: 0, duration: 1, actions: [{ kind: "thought", count: 1 }, { kind: "read_file", count: 1 }] });
});

test("turn summaries use the drawn action sentence and fold later kinds into steps 2uw", () => {
  assert.equal(responseSummarySentence(responseSummary([thought("morning", 30)])), "Thought for a moment");

  const sales = [thought("t1", 10), thought("t2", 10), thought("t3", 10), tool("r1", "read_file"), tool("r2", "read_file"), tool("run", "run_script"), { type: "notice", key: "delivery", event: { type: "files.delivered", data: { items: [{}] } } }];
  assert.equal(responseSummarySentence(responseSummary(sales)), "Thought 3 times, read 2 files, ran a script, and shared a file");
  const emptyDelivery = { type: "notice", key: "empty-delivery", event: { type: "files.delivered", data: { items: [] } } };
  assert.equal(responseSummarySentence(responseSummary([...sales, emptyDelivery])), "Thought 3 times, read 2 files, ran a script, and shared a file");

  const busy = [...Array.from({ length: 6 }, (_, i) => tool(`r${i}`, "read_file")), ...Array.from({ length: 3 }, (_, i) => tool(`w${i}`, "write_file")), ...Array.from({ length: 4 }, (_, i) => tool(`s${i}`, "shell")), ...Array.from({ length: 4 }, (_, i) => tool(`a${i}`, "ask")), ...Array.from({ length: 5 }, (_, i) => tool(`f${i}`, "fetch_url"))];
  assert.equal(responseSummarySentence(responseSummary(busy)), "Read 6 files, created 3 files, ran 4 commands, and 9 more steps");

  const failed = responseSummary([tool("failed", "read_file", false)]);
  assert.equal(responseSummarySentence(failed), "Read a file");
  assert.equal(failed.failed, 1);
});

test("an automatic announced-action continuation is named in the turn sentence 2vt", () => {
  const continued = { type: "notice", key: "retry", event: { type: "model.retry", data: { reason: "announced_action" } } };
  assert.equal(responseSummarySentence(responseSummary([continued])), "Continued once");
});

test("every dispatcher tool has the design page vocabulary 2uw", () => {
  const names = ["read_file", "list_dir", "write_file", "edit_file", "search", "shell", "remember", "recall", "fetch_url", "web_search", "run_script", "call_service", "delegate", "chat_history", "cronjob", "image", "todo", "ask", "process", "code"];
  for (const name of names) {
    const sentence = responseSummarySentence(responseSummary([tool(name, name)]));
    assert.doesNotMatch(sentence, /^Used /, name);
  }
});

test("only completed agent entries with no content are omitted from Chat", () => {
  assert.equal(hasVisibleChatContent({ type: "agent", key: "empty", done: true }), false);
  assert.equal(hasVisibleChatContent({ type: "agent", key: "reasoning", reasoning: "thinking", done: true }), true);
  assert.equal(hasVisibleChatContent({ type: "agent", key: "answer", text: "done", done: true }), true);
  assert.equal(hasVisibleChatContent({ type: "agent", key: "streaming", done: false }), true);
  assert.equal(hasVisibleChatContent({ type: "tool", key: "tool" }), true);
  assert.equal(hasVisibleChatContent({ type: "notice", key: "notice" }), true);
  assert.equal(hasVisibleChatContent({ type: "notice", key: "empty-delivery", event: { type: "files.delivered", data: { items: [] } } }), false);
  assert.equal(hasVisibleChatContent({ type: "notice", key: "delivery", event: { type: "files.delivered", data: { items: [{}] } } }), true);
  assert.equal(hasVisibleChatContent({ type: "notice", key: "malformed-delivery", event: { type: "files.delivered", data: {} } }), true);
  assert.equal(hasVisibleChatContent({ type: "notice", key: "routine-done", event: { type: "run.stopped", data: { reason: "done" } } }), false);
  assert.equal(hasVisibleChatContent({ type: "notice", event: { type: "project.instructions_loaded", data: { files: [] } } }), false);
  assert.equal(hasVisibleChatContent({ type: "notice", event: { type: "project.instructions_loaded", data: { files: ["AGENT_B.md"] } } }), true);
  assert.equal(hasVisibleChatContent(null), true);
});

// Item 2mu's W0: CONFIRM OR REFUTE THE CHANGING-KEY THEORY BY OBSERVATION before
// touching anything. The operator, 2026-09-27 03:10: "when the agent thinks you
// still cant expand the carrot — it flashes if you try but nothing."
//
// The theory is confirmed, and the key changes for a reason the item did not name:
// not per delta, but at the FIRST TEXT DELTA. One agent item streaming reasoning
// with no text yet falls through to the leading block and keeps its own key; the
// moment that same item gains any text it takes the prose branch and its thought
// is split out under a `thought:` prefix. reasoning.js keys its views and its
// `expanded` set by exactly that key and drops every view whose key went unused in
// a pass — so the fold the operator opened is looked up under a key that no longer
// exists, renders shut, and its view is discarded. One frame open, then shut.
test("a live thought keeps one key from its first delta to its last", () => {
  const keysFor = (item) => responseBlocks([item]).flatMap((block) => block.steps.map((step) => step.key));

  // Streaming: reasoning has arrived, text has not.
  const thinking = { type: "agent", key: "turn:r643:1", reasoning: "weighing it up", text: "", done: false };
  const whileThinking = keysFor(thinking);
  assert.deepEqual(whileThinking, ["thought:turn:r643:1"], "the live thought's key");

  // The same item, one text delta later. THIS is the key that used to change.
  const answering = { ...thinking, text: "Here is" };
  assert.deepEqual(keysFor(answering), whileThinking, "the key changed when the first text delta arrived, which is the flash");

  // And through to done.
  assert.deepEqual(keysFor({ ...answering, text: "Here is the answer.", done: true }), whileThinking);
});

test("activity labels use recorded targets and the latest tool outcome", () => {
  const edit = { ...tool("edit", "edit_file"), args: { path: "out/audit.ps1" } };
  const shell = { ...tool("run", "shell"), args: { command: 'pwsh.exe -NoProfile -ExecutionPolicy Bypass -File "out/my audit.ps1" -Quick' } };
  assert.equal(concreteToolLabel(shell), "Ran my audit.ps1");
  assert.equal(concreteToolLabel({ ...shell, args: { command: 'pwsh -Command "Get-Content audit.ps1"' } }), "Ran PowerShell command");
  assert.equal(concreteToolLabel({ ...edit, name: "fetch_url", args: { url: "https://example.org/a" } }), "Fetched example.org");
  assert.equal(lastActivityLabel([shell, edit, thought("later", 4)]), "last edited audit.ps1");
  assert.equal(lastActivityLabel([{ ...edit, result: { ok: false } }]), "last edited audit.ps1 (failed)");
  assert.equal(lastActivityLabel([thought("first", 1)]), "");
});
test("file summaries distinguish observed writes from unchanged and failed calls", () => {
  const write = (key, diff) => ({ ...tool(key, "write_file"), result: { ok: true, file_changes: diff ? [{ diff }] : [] } });
  const summary = responseSummary([
    write("overwrite", "--- a/file.txt\n+++ b/file.txt"),
    write("unchanged", ""),
    tool("failure", "edit_file", false),
    write("create", "--- /dev/null\n+++ b/file.txt"),
  ]);
  assert.deepEqual(summary.actions.map(action => action.kind), ["changed_file", "file_failed", "created_file"]);
});

test("a turn's head counts each changed file once, a command's changes included 36k", () => {
  const edit = (key, path, diff = `--- a/${path}\n+++ b/${path}`) => ({ ...tool(key, "edit_file"), result: { ok: true, file_changes: [{ path, diff }] } });
  assert.equal(finishedWorkSentence(responseSummary([edit("a", "notes.txt"), edit("b", "notes.txt"), edit("c", "notes.txt")])), "changed a file");
  const command = { ...tool("cmd", "shell"), result: { ok: true, file_changes: [{ path: "a.txt", diff: "--- a/a.txt\n+++ b/a.txt" }, { path: "b.txt", diff: "--- /dev/null\n+++ b/b.txt" }, { status: "partial_workspace", watched: 128, of: 300 }] } };
  assert.equal(finishedWorkSentence(responseSummary([command, edit("d", "a.txt")])), "ran a command, changed a file, created a file");
  const readOnly = { ...tool("ls", "shell"), result: { ok: true, file_changes: [{ status: "partial_workspace", watched: 128, of: 300 }] } };
  assert.equal(finishedWorkSentence(responseSummary([readOnly])), "ran a command");
});

test("command labels use the chat folder and keep original source for expansion", () => {
  const folder = "C:\\work\\fixture folder";
  for (const prefix of ["cd 'C:\\work\\fixture folder'; ", 'Set-Location -LiteralPath "C:\\work\\fixture folder"\n', "Set-Location -Path .; "]) {
    const command = prefix + "git status";
    const args = { command };
    assert.equal(shortToolTarget("shell", args, folder), "git status");
    assert.equal(shortToolTarget("process", { action: "start", command }, folder), "git status");
    assert.equal(shortToolTarget("run_script", { language: "powershell", source: command }, folder), "git status");
    assert.equal(concreteToolLabel({ name: "shell", args, result: { ok: true } }, folder), "Ran git status");
    assert.equal(args.command, command);
  }
  assert.equal(shortToolTarget("shell", { command: "cd 'C:\\work\\a;b'; Get-Content readme.txt" }, folder), "Get-Content readme.txt in a;b");
  assert.equal(shortToolTarget("shell", { command: "cd 'C:\\work\\different'" }, folder), "cd different");
  assert.equal(shortToolTarget("shell", { command: 'Write-Output "secret; text"' }, folder), "a command");
  assert.equal(shortToolTarget("run_script", { language: "powershell", source: "git status; Write-Output fixture" }, folder), "PowerShell script");
});
