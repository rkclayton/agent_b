import assert from "node:assert/strict";
import test from "node:test";

import { agentAuthor, appRobotStatus, chatName, chatRowText, chatWaitKind, openSessions, sessionTitle } from "./chat-lifecycle.js";

const idle = {
  id: "s2",
  agent_name: "Coder",
  b_connection: "Acme LAB",
  created_at: "2026-09-07T12:00:00Z",
  closed: false,
  run: { status: "idle" },
  timeline: [
    { type: "run.started", run_id: "r1" },
    { type: "run.stopped", run_id: "r1", ts: "2026-09-22T16:47:00Z" },
    { type: "run.started", run_id: "r2" },
  ],
  chat: [
    { type: "user", text: "Summarize the attached contract\nKeep headings." },
    { type: "tool", name: "write_file", args: { path: "notes.md" }, result: { ok: true } },
    { type: "tool", name: "edit_file", args: { path: "todo.md" }, result: { ok: true } },
    { type: "notice", event: { type: "memory.noted" } },
  ],
};

// Item 2go (v1.2.5), the operator: "i want it to display like this:
// MM:DD · Chat name · × , nothing more."
test("Chat row is only the chat's truthful name", () => {
	assert.equal(chatRowText({ ...idle, label: "summarize 2 contracts" }), "summarize 2 contracts");
	assert.equal(chatRowText(idle), "Summarize the attached contract", "an unnamed chat uses its first user line");
	assert.equal(chatName({ ...idle, label: "null" }), "Summarize the attached contract");
	assert.equal(chatName({ ...idle, label: null, chat: [] }), "New chat");
});

test("Whole-app robot state gives waiting priority and reports every true detail", () => {
	const sessions = { open: { id: "open", run: { status: "running" }, model_unreachable: true }, other: { id: "other", run: { status: "paused" }, pending_approval: true }, scheduled: { id: "scheduled", run: { status: "queued" } } };
	assert.deepEqual(appRobotStatus(sessions, "open"), { state: "waiting", label: "1 waiting for you · 2 running · model unreachable" });
	assert.deepEqual(appRobotStatus({ open: { id: "open", run: { status: "idle" } } }, "open"), { state: "idle", label: "idle" });
});

test("Open chat list excludes durable closed sessions", () => {
  assert.deepEqual(openSessions({ s2: idle, s3: { ...idle, id: "s3", closed: true } }).map((session) => session.id), ["s2"]);
});

test("wait marks distinguish permission from questions, phone requests and setup", () => {
  const wait = kind => ({ run: { status: "paused" }, pending_approval: { event: { data: { kind } } } });
  for (const kind of ["shell", "credential", "agent_job"]) assert.equal(chatWaitKind(wait(kind)), "permission");
  for (const kind of ["question", "photo", "network", "cycle"]) assert.equal(chatWaitKind(wait(kind)), "question");
  assert.equal(chatWaitKind({ run: { status: "paused" } }), "question");
  assert.equal(chatWaitKind({ ...wait("shell"), closed: true }), "");
  assert.equal(chatWaitKind({ run: { status: "idle" } }), "");
});

test("Assistant labels use only role and the header names the selected agent", () => {
  assert.equal(agentAuthor(idle), "agent_b");
  assert.equal(agentAuthor({ ...idle, read_only_history: true }), "agent_b");
  assert.equal(sessionTitle(idle), "Coder");
  assert.equal(sessionTitle({ ...idle, read_only_history: true, workspace: "C:\\code\\acme" }), "Coder");
});
