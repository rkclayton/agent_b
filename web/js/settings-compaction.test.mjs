import assert from "node:assert/strict";
import test from "node:test";

import { compactionLines } from "./settings-connections.js";

test("a model's compaction lines read as percents with their tokens; blank is the installation's or off 36n", () => {
  assert.deepEqual(compactionLines({}, .9, 200000), { hardValue: "", hardNote: "blank: 90% · 180,000 tokens", softValue: 65, softNote: "130,000 tokens" });
  assert.deepEqual(compactionLines({ compact_at_pct: .75, compact_when_done_pct: .6 }, .9, 100000), { hardValue: 75, hardNote: "75,000 tokens", softValue: 60, softNote: "60,000 tokens" });
  assert.deepEqual(compactionLines({ compact_when_done_pct: 0 }, .9, 100000).softNote, "off");
  assert.equal(compactionLines({ compact_at_pct: .5 }, .9, 100000).softValue, 50, "never above the hard line");
  assert.equal(compactionLines({}, .9, 0).hardNote, "blank: 90%");
});
