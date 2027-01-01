import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { readFile } from "node:fs/promises";
import test from "node:test";
const load = async name => JSON.parse(await readFile(new URL(`../docs/agents-fixtures/${name}.json`, import.meta.url)));
const uuid = /^[0-9a-f]{8}-[0-9a-f]{4}-[1-5][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/i, hash = /^[0-9a-f]{64}$/;
const checks = {
  agent: x => uuid.test(x.id) && ["baseline", "custom"].includes(x.kind) && x.revision > 0 && x.defaults,
  revision: x => uuid.test(x.agent_id) && x.revision > 0 && x.assigned_by === "pc" && hash.test(x.instructions_hash),
  baseline_registry: x => Array.isArray(x) && x.length > 0 && x.every(v => hash.test(v.instructions_hash) && /^v\d+\.\d+\.\d+$/.test(v.first_shipped_in)),
  change: x => uuid.test(x.change_id) && uuid.test(x.agent_id) && x.base_revision > 0 && hash.test(x.base_hash) && Object.keys(x.patch ?? {}).length > 0,
  chat_binding: x => uuid.test(x.agent_id) && ["created", "use_latest", "continue_with", "migrated"].includes(x.event) && (x.bound_hash === null || hash.test(x.bound_hash)),
  turn: x => x.turn > 0 && uuid.test(x.agent_id) && (x.hash === null || hash.test(x.hash)),
  memory_note: x => uuid.test(x.agent_id) && x.note && x.origin_device && x.seq > 0,
  tombstone: x => uuid.test(x.agent_id) && x.deleted_at && x.device && uuid.test(x.change_id)
};
test("agents-1 valid fixtures match every documented record shape", async () => { const f = await load("valid"); assert.deepEqual(Object.keys(f).sort(), Object.keys(checks).sort()); for (const [n,c] of Object.entries(checks)) assert.ok(c(f[n]), n); });
test("agents-1 invalid fixtures fail for every documented reason", async () => { const f = await load("invalid"); assert.deepEqual(Object.keys(f).sort(), Object.keys(checks).sort()); for (const [n,c] of Object.entries(checks)) { assert.match(f[n]._reason, /\S/); assert.equal(Boolean(c(f[n])), false, `${n}: ${f[n]._reason}`); } });
test("the shipped baseline adds only the approved learning and condensing instructions since v1.92.0", async () => {
  const fixture = async name => (await readFile(new URL(`../docs/agents-fixtures/${name}`, import.meta.url), "utf8")).replace(/\r\n/g, "\n");
  const historic = await fixture("baseline.txt");
  assert.equal(createHash("sha256").update(historic).digest("hex"), "b10379a98c66906fd172170e700ade3d839fcdda47d5c238173655ca27366c50");
  const earlier = (await fixture("baseline-v1.73.0.txt")).replaceAll("Agent_b", "agent_b"), approved = await fixture("baseline-v1.92.0.txt");
  assert.equal(approved, earlier.replace(/^To add a folder or ZIP as a skill.*\n/m, ""));
  const prompt = await readFile(new URL("../prompts/system.md", import.meta.url), "utf8");
  const shipped = prompt.replace(/^<!-- Harness blocks: ([^>]+) -->\r?\n/, "").replace(/\r\n/g, "\n");
  const current = await fixture("baseline-v1.102.1.txt");
  assert.equal(current, approved.replace(
    "Remember only a correction the user gave, a preference they stated, or a fact about their project you had to discover.",
    "Save corrections, stated preferences and lasting facts you had to discover. When you finish work you would repeat, write or update a skill for it. When a listed skill fits the task, read it before you start. Leave one-off results in the chat, and do not save again what is already saved."
  ));
  assert.equal(createHash("sha256").update(current).digest("hex"), "f8c6492647b2864d56a0eb97f6bfb4b7927910b02aa50a669a50011bb303a36a");
  const next = await fixture("baseline-v1.106.0.txt");
  assert.equal(next, current.replace("Current working directory:", "When this chat grows large, agent_b automatically condenses older work so the run can continue. It keeps the current task, tracks open tasks separately and retains recent work as space allows. Large work can start at any point.\nCurrent working directory:"));
  assert.equal(createHash("sha256").update(next).digest("hex"), "d618ad4ee6d649be6d666b89642cbda89786f40912e70cee30ee2cb7a4fa92a4");
  assert.equal(shipped, next);
  assert.deepEqual([...prompt.matchAll(/\{\{([a-z_]+)\}\}/g)].map(x => x[1]), ["workspace","network_boundary","media_capabilities","agent","project","memory","date","os_context"]);
});
