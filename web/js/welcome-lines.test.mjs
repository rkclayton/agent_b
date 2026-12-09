// Item 36g (34b check 3): the empty chat's saying.
import assert from "node:assert/strict";
import test from "node:test";
import { WELCOME_LINES, drawLine } from "./welcome-lines.js";

const memory = () => { const values = new Map(); return { getItem: (key) => values.get(key) ?? null, setItem: (key, value) => values.set(key, String(value)), values }; };

test("at least a hundred distinct short sayings are bundled", () => {
  assert.ok(WELCOME_LINES.length >= 100, `${WELCOME_LINES.length} lines`);
  assert.equal(new Set(WELCOME_LINES).size, WELCOME_LINES.length);
  for (const line of WELCOME_LINES) assert.ok(line.length > 0 && line.length <= 60, line);
});

test("a chat keeps its saying; the pool is used up before a saying repeats, never twice in a row", () => {
  const storage = memory();
  const first = drawLine("chat-a", storage);
  assert.equal(drawLine("chat-a", storage), first, "the same chat shows the same saying");
  const seen = [first];
  for (let index = 1; index < WELCOME_LINES.length; index++) seen.push(drawLine(`chat-${index}`, storage));
  assert.equal(new Set(seen).size, WELCOME_LINES.length, "every saying once before any repeats");
  for (let round = 0; round < 50; round++) {
    const before = drawLine(`last-${round}`, storage);
    const after = drawLine(`next-${round}`, storage);
    assert.notEqual(after, before);
  }
});

test("the record of chats is bounded", () => {
  const storage = memory();
  for (let index = 0; index < 500; index++) drawLine(`chat-${index}`, storage);
  const state = JSON.parse(storage.getItem("agentb.welcome"));
  assert.ok(state.chats.length <= 64, `${state.chats.length} kept`);
});
