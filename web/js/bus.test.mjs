import assert from "node:assert/strict";
import test from "node:test";
import { splitSource } from "../../tests/split-sources.mjs";

globalThis.document = { hidden: false, getElementById: () => null, addEventListener: () => {} };
globalThis.window = { addEventListener: () => {} };
const stored = new Map();
globalThis.sessionStorage = { getItem: (key) => stored.get(key) || null, setItem: (key, value) => stored.set(key, value) };
globalThis.EventSource = class { addEventListener() {} };
const { loadSessionHistory, reduce, setSelection, store, subscribe, subscribeBeforePatch } = await import("./bus.js");

test("selecting metadata-only history hydrates the bounded session projection 2qc", async () => {
	const proposal = { id: "proposal-1", plan_proposals: [{ id: "draft" }] };
	globalThis.fetch = async (path) => {
		assert.equal(path, "/api/state?session=retained");
		return { ok: true, json: async () => ({ sessions: { retained: { id: "retained", role: "b", history_total: 4, history_start: 0, messages: [proposal], chat: [{ key: "newest" }], cursor: { generation: "retained", offset: 4 }, run: { status: "idle" } } }, replay: false, connections: [], config: {} }) };
	};
	reduce({ type: "snapshot", data: { sessions: { retained: { id: "retained", role: "b", history_total: 4, history_start: 4, messages: null, chat: null, cursor: { generation: "retained", offset: 4 }, run: { status: "idle" } } }, replay: false, connections: [], config: {} } });
	setSelection("agent_b", "retained");
	for (let attempt = 0; attempt < 20 && !Array.isArray(store.sessions.retained.messages); attempt++) await new Promise((resolve) => setTimeout(resolve, 0));
	assert.deepEqual(store.sessions.retained.messages, [proposal]);
	assert.deepEqual(store.sessions.retained.chat, [{ key: "newest" }]);
});

test("replay selection never jumps ahead of its streamed projection patches", async () => {
	let fetched = false;
	globalThis.fetch = async () => { fetched = true; throw new Error("replay must not fetch final state"); };
	reduce({ type: "snapshot", data: { sessions: { replayed: { id: "replayed", role: "b", history_total: 129, history_start: 129, messages: null, chat: null, cursor: { generation: "replay", offset: 0 }, run: { status: "idle" } } }, replay: true, connections: [], config: {} } });
	setSelection("agent_b", "replayed");
	await new Promise((resolve) => setTimeout(resolve, 0));
	assert.equal(fetched, false);
});

test("a cold live chat keeps its cursor and turn time across metadata updates", () => {
  snapshot({ chat: null, messages: null, timeline: null, history_total: 21, last_activity: "2026-12-01T10:00:00Z" });
  let reads = 0;
  globalThis.fetch = async () => { reads++; throw new Error("an unselected cold chat does not fetch"); };
  patch(11, [
    { op: "append", path: "/chat", value: { key: "next" } },
    { op: "append", path: "/messages", value: { role: "assistant", content: "answer" } },
    { op: "append", path: "/timeline", value: { type: "message.appended" } },
    { op: "replace", path: "/run/status", value: "running" },
  ]);
  assert.equal(store.sessions.main.cursor.offset, 11);
  assert.equal(store.sessions.main.run.status, "running");
  assert.equal(store.sessions.main.history_total, 22);
  assert.equal(store.sessions.main.chat, null);
  const partial = { ...store.sessions.main };
  delete partial.last_activity;
  reduce({ type: "snapshot", data: { incremental: true, sessions: { main: partial } } });
  assert.equal(store.sessions.main.last_activity, "2026-12-01T10:00:00Z");
  assert.equal(reads, 0);
});

test("a late transcript page applies the durable turns that arrived during its request", async () => {
  const pending = Promise.withResolvers();
  const requested = Promise.withResolvers();
  globalThis.fetch = async () => {
    requested.resolve();
    return { ok: true, json: () => pending.promise };
  };
  snapshot({ chat: null, messages: null, timeline: null, history_total: 1 });
  const cursor = store.sessions.main.cursor;
  setSelection("agent_b", "main");
  await requested.promise;
  patch(11, [
    { op: "append", path: "/chat", value: { key: "second" } },
    { op: "append", path: "/messages", value: { role: "user" } },
  ]);
  patch(12, [{ op: "append", path: "/chat", value: { key: "third" } }]);
  pending.resolve({ sessions: { main: {
    id: "main", cursor, messages: [], timeline: [], chat: [{ key: "original" }], history_total: 1,
  } } });
  for (let attempt = 0; attempt < 20 && !store.sessions.main.chat; attempt++) {
    await new Promise(resolve => setTimeout(resolve, 0));
  }
  assert.deepEqual(store.sessions.main.chat.map(row => row.key), ["original", "second", "third"]);
  assert.equal(store.sessions.main.cursor.offset, 12);
  assert.equal(store.sessions.main.history_total, 3);
});

test("older chat history prepends one fifty-entry page at a time 2qc", async () => {
	const calls = [];
	globalThis.fetch = async (path) => {
		calls.push(path);
		const before = Number(new URL(`http://local${path}`).searchParams.get("before"));
		const start = Math.max(0, before - 50);
		return { ok: true, json: async () => ({ session_id: "main", start, before, total: 3000, chat: Array.from({ length: before - start }, (_, index) => ({ key: `m${start + index}` })) }) };
	};
	snapshot({ chat: Array.from({ length: 50 }, (_, index) => ({ key: `m${2950 + index}` })), history_start: 2950, history_total: 3000 });
	for (let page = 0; page < 59; page++) await loadSessionHistory("main", true);
	assert.equal(store.sessions.main.history_start, 0);
	assert.equal(store.sessions.main.history_end, 350);
	assert.equal(store.sessions.main.chat.length, 350);
	assert.equal(store.sessions.main.chat[0].key, "m0");
	assert.equal(calls.length, 59);
});

// Each fixture snapshot is a new log generation: within one generation a
// server's offsets only grow, and a snapshot behind what the page holds is kept
// out (see "a snapshot older than patches already applied").
let generation = 0;
function snapshot(session = {}) {
  generation++;
  reduce({ type: "snapshot", data: { sessions: { main: { id: "main", cursor: { generation: `g${generation}`, offset: 10 }, run: { status: "idle" }, tools: [], messages: [], timeline: [], ...session } }, replay: false, connections: [], config: {} } });
}
function patch(offset, operations, previous = offset - 1) {
  reduce({ type: "projection.patch", data: { schema_version: 1, session_id: "main", previous_cursor: { generation: `g${generation}`, offset: previous }, cursor: { generation: `g${generation}`, offset }, operations } });
}

test("browser applies authoritative replace and append operations", () => {
  snapshot({ model_turns: 4 });
  patch(11, [{ op: "replace", path: "/model_turns", value: 5 }], 10);
  patch(12, [{ op: "append", path: "/timeline", value: { type: "model.response", data: { turn: 5 } } }], 11);
  assert.equal(store.sessions.main.model_turns, 5);
  assert.equal(store.sessions.main.timeline.length, 1);
  assert.equal(store.sessions.main.cursor.offset, 12);
});

test("append initializes an omitted empty projected string", () => {
  snapshot({
    run: { status: "running" },
    chat: [{ type: "agent", key: "turn:r1:1", reasoning: "thinking" }],
  });
  patch(11, [
    { op: "append", path: "/run/partial", value: "answer" },
    { op: "append", path: "/chat/turn:r1:1/text", value: "answer" },
  ], 10);
  assert.equal(store.sessions.main.run.partial, "answer");
  assert.equal(store.sessions.main.chat[0].text, "answer");
  assert.equal(store.sessions.main.cursor.offset, 11);
  reduce({ type: "chat.list.patch", data: { operation: "activity", session_id: "main", last_activity: "2026-10-07T13:00:00Z" } }); assert.equal(store.sessions.main.last_activity, "2026-10-07T13:00:00Z");
});

test("projection patch cost stays constant at a full stored bound 2pd", () => {
  const measure = (count) => {
    const chat = Array.from({ length: count }, (_, index) => ({ key: String(index), text: "" }));
    snapshot({ chat });
    let entryReads = 0;
    store.sessions.main.chat = new Proxy(store.sessions.main.chat, { get(target, key, receiver) {
      if (/^\d+$/.test(String(key))) entryReads++;
      return Reflect.get(target, key, receiver);
    }});
    let offset = 10;
    const started = performance.now();
    for (let index = 0; index < 2000; index++) patch(++offset, [{ op: "append", path: `/chat/${count - 1}/text`, value: "x" }], offset - 1);
    return { ms: performance.now() - started, entryReads };
  };
  const one = measure(1), full = measure(2000);
  console.log(`projection.patch wall one=${one.ms.toFixed(3)}ms full=${full.ms.toFixed(3)}ms; verdict entry_reads one=${one.entryReads} full=${full.entryReads}`);
  assert.equal(full.entryReads, one.entryReads, `projection.patch work grew: one_chat=${one.entryReads} entry reads full_2000_chats=${full.entryReads} entry reads`);
  const planted = (count) => {
    const chat = Array.from({ length: count }, (_, index) => ({ key: String(index) }));
    let inspected = 0;
    chat.find((entry) => { inspected++; return entry.key === String(count - 1); });
    return inspected;
  };
  assert.ok(planted(2000) > planted(1), `pre-v1.57 full-copy projection was not rejected: one_chat=${planted(1)} full_2000_chats=${planted(2000)} entry reads`);
});

test("projection replacement cannot merge stale budget/tool fields", () => {
  snapshot({ tools: [{ name: "removed", marginal_tokens: 145 }], budget: { tool_marginal_tokens: { removed: 145 } } });
  patch(11, [
    { op: "replace", path: "/tools", value: [{ name: "read_file", marginal_tokens: 20 }] },
    { op: "replace", path: "/budget", value: { categories: { tools: 100 }, tool_marginal_tokens: { read_file: 20 } } },
  ], 10);
  assert.deepEqual(store.sessions.main.tools.map((tool) => tool.name), ["read_file"]);
  assert.equal(store.sessions.main.budget.tool_marginal_tokens.removed, undefined);
});

test("mutable messages and immutable History records arrive as separate projected fields", () => {
  snapshot();
  const original = { type: "message.appended", data: { message: { id: "result-1", content: "complete tool result" } } };
  patch(11, [
    { op: "replace", path: "/messages", value: [{ id: "result-1", content: "[elided: complete tool result]", elided: true }] },
    { op: "replace", path: "/timeline", value: [original] },
  ], 10);
  assert.equal(store.sessions.main.messages[0].content, "[elided: complete tool result]");
  assert.equal(store.sessions.main.timeline[0].data.message.content, "complete tool result");
});

test("turn-two parallel approval projects independently of sibling tool rows", () => {
	const chat = [
		{ type: "user", key: "message:first", text: "first turn" },
		{ type: "user", key: "message:second", text: "second turn" },
		{ type: "tool", key: "tool:list", text: "running" },
		{ type: "tool", key: "tool:read", text: "running" },
	];
	snapshot({ chat });
	const pending = { type: "notice", key: "event:1993", event: { type: "approval.required", data: { call_id: "shell-2", name: "shell.operator_command" } } };
	patch(11, [
		{ op: "replace", path: "/pending_approval", value: pending },
		{ op: "append", path: "/chat", value: pending },
	], 10);
	assert.equal(store.sessions.main.pending_approval.event.data.call_id, "shell-2");
	assert.equal(store.sessions.main.chat.length, 5);
	assert.equal(store.sessions.main.chat[2].key, "tool:list");
});

test("parallel stop updates preserve existing Chat rows", () => {
	const user = { type: "user", key: "message:user", text: "keep this visible" };
	snapshot({ chat: [user, { type: "tool", key: "tool:shell", text: "running" }, { type: "tool", key: "tool:read", text: "running" }] });
	patch(11, [
		{ op: "upsert", path: "/chat/tool:shell", value: { type: "tool", key: "tool:shell", text: "canceled" } },
		{ op: "upsert", path: "/chat/tool:read", value: { type: "tool", key: "tool:read", text: "canceled" } },
	], 10);
	assert.strictEqual(store.sessions.main.chat[0], user);
	assert.deepEqual(store.sessions.main.chat.map((entry) => entry.text), ["keep this visible", "canceled", "canceled"]);
});

test("queued count reconstructs from projected state", () => {
	snapshot({ queued_messages: 0 });
	patch(11, [{ op: "replace", path: "/queued_messages", value: 2 }], 10);
	assert.equal(store.sessions.main.queued_messages, 2);
});

test("before-patch subscribers can preserve a queued message before removal", () => {
	snapshot({ queued_message_ids: ["m2"], chat: [{ type: "user", key: "message:m2", text: "send later" }] });
	let preserved = "";
	const unsubscribe = subscribeBeforePatch((state, event) => {
		if (event.data.session_id !== "main") return;
		const session = state.sessions.main;
		const id = session.queued_message_ids?.[0];
		preserved = session.chat?.find((entry) => entry.key === `message:${id}`)?.text || preserved;
	});
	patch(11, [
		{ op: "replace", path: "/chat", value: [] },
		{ op: "replace", path: "/queued_message_ids", value: [] },
	], 10);
	unsubscribe();
	assert.equal(preserved, "send later");
});

test("projection-neutral tape events advance the cursor without rerendering views", () => {
  snapshot();
  let notifications = 0;
  const unsubscribe = subscribe((_state, event) => { if (event.type !== "init") notifications++; });
  patch(11, [], 10);
  assert.equal(store.sessions.main.cursor.offset, 11);
  assert.equal(notifications, 0);
  unsubscribe();
});

test("one agent and chat selection object persists across page loads", () => {
  snapshot();
  setSelection("agent_b", "main");
  assert.deepEqual(store.selection, { agent_id: "agent_b", session_id: "main", surface: { kind: "chat", key: "main" } });
  assert.equal(stored.get("agentb.selection"), JSON.stringify(store.selection));
  reduce({ type: "snapshot", data: { sessions: store.sessions, replay: false, connections: [], config: {} } });
  assert.deepEqual(store.selection, { agent_id: "agent_b", session_id: "main", surface: { kind: "chat", key: "main" } });
});

test("session-scoped UI error evidence never notifies rendering subscribers", () => {
  snapshot();
  let notifications = 0;
  const unsubscribe = subscribe((_state, event) => { if (event.type !== "init") notifications++; });
  reduce({ type: "ui.error", data: { kind: "console.error", message: "render failed" } });
  assert.equal(store.error.message, "render failed");
  assert.equal(notifications, 0);
  reduce({ type: "error", data: { where: "server", message: "request failed" } });
  assert.equal(notifications, 1);
  unsubscribe();
});

test("successful probe projects a discovered context size into the live connection", () => {
  const connection = { id: "new", reasoning: { valid_efforts: [] }, context: { n_ctx: 0 }, capabilities: {} };
  reduce({ type: "snapshot", data: { sessions: {}, connections: [connection], config: { connections: [structuredClone(connection)] } } });
  reduce({ type: "connection.probed", data: { connection_id: "new", capabilities: { n_ctx: 32768, valid_efforts: ["low"] } } });
  assert.equal(store.connections[0].context.n_ctx, 32768);
  assert.equal(store.config.connections[0].context.n_ctx, 32768);
  assert.deepEqual(store.connections[0].reasoning.valid_efforts, ["low"]);
});

test("pending agent connection changes are projected and cleared by terminal events", () => {
  snapshot();
  const change = { agent_id: "coder", from: "old", to: "new", requested_at: "now" };
  reduce({ type: "agent.connection_change", data: { status: "pending", change } });
  assert.deepEqual(store.agent_connection_changes.coder, change);
  reduce({ type: "agent.connection_change", data: { status: "cancelled", agent_id: "coder" } });
  assert.equal(store.agent_connection_changes.coder, undefined);
});

test("a patch the snapshot already holds is skipped, not applied twice and not a resync", () => {
  snapshot({ model_turns: 4, timeline: [] });
  // The snapshot at offset 10 already includes records 9 and 10.
  patch(9, [{ op: "append", path: "/timeline", value: { type: "model.response" } }], 8);
  patch(10, [{ op: "replace", path: "/model_turns", value: 99 }], 9);
  assert.equal(store.sessions.main.timeline.length, 0);
  assert.equal(store.sessions.main.model_turns, 4);
  assert.equal(store.sessions.main.cursor.offset, 10);
  patch(11, [{ op: "replace", path: "/model_turns", value: 5 }], 10);
  assert.equal(store.sessions.main.model_turns, 5);
});

test("a restored chat with messages is never selected for the operator; an empty chat may be", () => {
  // Item 2es: after a restart the retained s7 was picked and looked like a new chat.
  setSelection("agent_b", "");
  const base = { cursor: { generation: "g", offset: 10 }, run: { status: "idle" }, tools: [], timeline: [], role: "b" };
  reduce({ type: "snapshot", data: { sessions: { s7: { ...base, id: "s7", messages: [{ id: "m-1", role: "user", content: "earlier work" }] } }, replay: false, connections: [], config: {} } });
  assert.equal(store.active, "");
  assert.equal(store.selection.session_id, "");
  reduce({ type: "projection.patch", data: { schema_version: 1, session_id: "s7", previous_cursor: { generation: "g", offset: 10 }, cursor: { generation: "g", offset: 11 }, operations: [{ op: "replace", path: "/model_turns", value: 1 }] } });
  assert.equal(store.active, "", "a patch for a retained chat does not select it");
  reduce({ type: "snapshot", data: { sessions: { s7: { ...base, id: "s7", messages: [{ id: "m-1", role: "user", content: "earlier work" }] }, s8: { ...base, id: "s8", messages: [] } }, replay: false, connections: [], config: {} } });
  assert.equal(store.active, "s8");
  setSelection("agent_b", "s7");
  reduce({ type: "snapshot", data: { sessions: { s7: { ...base, id: "s7", messages: [{ id: "m-1", role: "user", content: "earlier work" }] } }, replay: false, connections: [], config: {} } });
  assert.equal(store.active, "s7", "the operator's own selection stands");
});

test("a snapshot older than patches already applied does not move a session backwards", () => {
  // v0.65.0/W8 (2er): the worker's approval card was never drawn because a
  // resync snapshot, fetched while its patches kept arriving, replaced them.
  const base = { run: { status: "running" }, tools: [], timeline: [], messages: [], role: "c", plan_id: "p" };
  reduce({ type: "snapshot", data: { sessions: { w: { ...base, id: "w", cursor: { generation: "g", offset: 10 } } }, replay: false, connections: [], config: {} } });
  reduce({ type: "projection.patch", data: { schema_version: 1, session_id: "w", previous_cursor: { generation: "g", offset: 10 }, cursor: { generation: "g", offset: 20 }, operations: [{ op: "replace", path: "/pending_approval", value: { event: { data: { name: "read_file.operator_override" } } } }] } });
  reduce({ type: "snapshot", data: { sessions: { w: { ...base, id: "w", cursor: { generation: "g", offset: 12 } } }, replay: false, connections: [], config: {} } });
  assert.equal(store.sessions.w.cursor.offset, 20);
  assert.equal(store.sessions.w.pending_approval?.event?.data?.name, "read_file.operator_override");
  reduce({ type: "snapshot", data: { sessions: { w: { ...base, id: "w", cursor: { generation: "g", offset: 30 }, pending_approval: null } }, replay: false, connections: [], config: {} } });
  assert.equal(store.sessions.w.cursor.offset, 30, "a newer snapshot still replaces the session");
});

test("a failed request says its family and status, never its path 35e", async () => {
	const { api } = await import("./bus.js");
	const previous = globalThis.fetch;
	globalThis.fetch = async () => ({ ok: false, status: 503, json: async () => ({ error: "busy" }) });
	try {
		const error = await api("/api/sessions/s-secret-7/messages?q=acme", {}).then(() => null, (failure) => failure);
		assert.equal(error.family, "sessions");
		assert.equal(error.status, 503);
		const other = await api("/elsewhere/s-secret-7", {}).then(() => null, (failure) => failure);
		assert.equal(other.family, "other");
	} finally { globalThis.fetch = previous; }
});

test("a refused decision on an approval card the run no longer holds settles without a page error 35e", async () => {
	const { api, ignoreStatus } = await import("./bus.js");
	const { readFile } = await import("node:fs/promises");
	const previous = globalThis.fetch;
	let status = 404;
	globalThis.fetch = async () => ({ ok: false, status, json: async () => ({ error: "call not found" }) });
	try {
		assert.equal(await api("/api/approve", { call_id: "c1" }).catch(ignoreStatus(404)), undefined);
		status = 500;
		const error = await api("/api/approve", { call_id: "c1" }).catch(ignoreStatus(404)).then(() => null, (failure) => failure);
		assert.deepEqual([error.family, error.status], ["approve", 500]);
	} finally { globalThis.fetch = previous; }
	const chat = splitSource("chat.js");
	assert.equal(chat.match(/api\("\/api\/approve", [^\n]*?\)\.catch\(ignoreStatus\(404\)\)/g)?.length, 2);
});
