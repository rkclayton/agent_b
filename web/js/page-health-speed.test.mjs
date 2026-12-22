import assert from "node:assert/strict";
import test from "node:test";
import { chatPicked, chatShown } from "./page-health.js";

test("a picked chat reports one open or one switch, and nothing for a new chat 3cd", () => {
  let now = 100;
  const posts = [], runtime = { performance: { now: () => now }, document: { hidden: false }, requestAnimationFrame: (fn) => { now += 8; fn(); } };
  const post = async (path, body) => { posts.push([path, body]); };
  const cold = { id: "a", history_total: 9, chat: null };
  chatPicked(cold, runtime);
  chatShown(cold, post, runtime);
  assert.equal(posts.length, 0, "rows are not here yet");
  now = 400;
  cold.chat = [{}];
  chatShown({ id: "b", chat: [{}] }, post, runtime);
  chatShown(cold, post, runtime);
  chatShown(cold, post, runtime);
  chatPicked(cold, runtime);
  chatShown(cold, post, runtime);
  chatPicked({ id: "new", history_total: 0, chat: [] }, runtime);
  chatShown({ id: "new", chat: [{}] }, post, runtime);
  assert.deepEqual(posts, [["/api/page-health", { chat_id: "a", chat_open_ms: 316 }], ["/api/page-health", { chat_id: "a", chat_switch_ms: 16 }]]);
});
