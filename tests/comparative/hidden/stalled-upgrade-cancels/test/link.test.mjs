import test from "node:test";
import assert from "node:assert/strict";
import { Link, upgrade } from "../src/link.mjs";

// A wait that ignores a stop must show up as a failing test, not as a test that sits
// there forever, so every wait here is given a quarter of a second to answer.
const within = (promise, ms = 250) => {
  let timer;
  return Promise.race([
    promise,
    new Promise((_, reject) => { timer = setTimeout(() => reject(new Error("still waiting")), ms); }),
  ]).finally(() => clearTimeout(timer));
};
const settled = async (promise) => within(promise).then(() => "resolved", (error) => error.message);

test("the handover completes when the peer answers", async () => {
  const link = new Link();
  const running = upgrade(link, {});
  link.emit("upgraded");
  assert.equal(await running, "upgraded");
});

test("a stalled handover ends when the caller stops", async () => {
  const link = new Link();
  const stop = new AbortController();
  const running = upgrade(link, { stop });
  stop.abort();
  assert.equal(await settled(running), "cancelled");
});

test("a caller who stopped before the ask gets their call back at once", async () => {
  const link = new Link();
  const stop = new AbortController();
  stop.abort();
  assert.equal(await settled(upgrade(link, { stop })), "cancelled");
});

test("stopping after an answer changes nothing", async () => {
  const link = new Link();
  const stop = new AbortController();
  const running = upgrade(link, { stop });
  link.emit("upgraded");
  assert.equal(await running, "upgraded");
  stop.abort();
});
