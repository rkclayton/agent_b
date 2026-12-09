import assert from "node:assert/strict";
import test from "node:test";

import { compactionFilesSummary } from "./compaction-row.js";

test("a prune's row counts the files with no read left and lists them 36m", () => {
  assert.equal(compactionFilesSummary({ files_without_read: 0 }), null);
  assert.equal(compactionFilesSummary({}), null);
  assert.deepEqual(compactionFilesSummary({ files_without_read: 1, files_without_read_named: ["src/a.go"] }), { label: "1 file no longer read", files: ["src/a.go"], more: "" });
  const many = Array.from({ length: 20 }, (_, index) => `f${index}.go`);
  assert.deepEqual(compactionFilesSummary({ files_without_read: 24, files_without_read_named: many }), { label: "24 files no longer read", files: many, more: "and 4 more" });
});
