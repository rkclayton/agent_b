import assert from "node:assert/strict";
import test from "node:test";

import { preserveNote } from "./settings-connections.js";

test("keeping reasoning is recommended while off, its cost said, unavailable where there is none 36j", () => {
  assert.deepEqual(preserveNote(false, { reasoning_emission: "structured" }), { available: true, note: "recommended: on · fills the context sooner" });
  assert.deepEqual(preserveNote(true, { reasoning_emission: "structured" }), { available: true, note: "fills the context sooner" });
  // a server never tested is offered it; one that returned no reasoning has nothing to keep
  assert.equal(preserveNote(false, {}).note.startsWith("recommended: on"), true);
  assert.deepEqual(preserveNote(false, { reasoning_emission: "none" }), { available: false, note: "This server returned no reasoning when tested" });
  // Eval's decision that reasoning stays off is not contradicted
  assert.equal(preserveNote(false, { reasoning_emission: "structured" }, { decision: { enabled: false } }).note, "fills the context sooner");
});
