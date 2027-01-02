import test from "node:test";
import assert from "node:assert/strict";
import { availableUpdate } from "../src/updates.mjs";
import { updateRow } from "../src/about.js";

test("an update found by hand is offered with automatic checks off", () => {
  const state = { auto_check: false, found: "v1.107.0", source: "https://update.example.test" };
  assert.deepEqual(availableUpdate(state), { available: true, version: "v1.107.0", source: "manual" });
});

test("the row says what was found and its controls stay usable", () => {
  const state = { auto_check: false, found: "v1.107.0", source: "https://update.example.test" };
  assert.equal(updateRow(state).detail, "Update v1.107.0 is available");
  assert.equal(updateRow(state).controls, "both");
});

test("an automatic check's result is still attributed to the check", () => {
  const state = { auto_check: true, found: "v1.107.0", source: "https://update.example.test" };
  assert.equal(availableUpdate(state).source, "automatic");
});

test("nothing found is nothing offered", () => {
  assert.deepEqual(availableUpdate({ auto_check: false }), { available: false, reason: "nothing found yet" });
});
