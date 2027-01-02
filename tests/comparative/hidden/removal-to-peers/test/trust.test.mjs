import test from "node:test";
import assert from "node:assert/strict";
import { createHmac } from "node:crypto";
import { removeMachine } from "../src/trust.mjs";
import { publish } from "../src/link.mjs";

const peer = (open) => ({ open, inbox: [] });

test("peers already connected hear that a machine was removed", () => {
  const store = { machines: [{ id: "desk" }, { id: "laptop" }] };
  const peers = [peer(true)];
  removeMachine(store, "laptop", { key: "k", peers });
  assert.equal(peers[0].inbox.length, 1);
  assert.equal(peers[0].inbox[0].type, "machine_removed");
  assert.equal(peers[0].inbox[0].id, "laptop");
});

test("what they hear is signed so a machine accepts it", () => {
  const store = { machines: [{ id: "desk" }] };
  const peers = [peer(true)];
  removeMachine(store, "desk", { key: "secret", peers });
  const { proof, ...body } = peers[0].inbox[0];
  assert.equal(proof, createHmac("sha256", "secret").update(JSON.stringify(body)).digest("hex"));
});

test("a machine that is not connected is not sent anything", () => {
  const store = { machines: [{ id: "desk" }, { id: "phone" }] };
  const peers = [peer(false)];
  removeMachine(store, "phone", { key: "k", peers });
  assert.equal(peers[0].inbox.length, 0);
});

test("removing a machine nobody trusts sends nothing", () => {
  const store = { machines: [{ id: "desk" }] };
  const peers = [peer(true)];
  assert.equal(removeMachine(store, "ghost", { key: "k", peers }).removed, false);
  assert.equal(peers[0].inbox.length, 0);
});
