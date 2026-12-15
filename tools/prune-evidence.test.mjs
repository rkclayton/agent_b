import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { applyPrune, planPrune } from "./prune-evidence.mjs";

test("the prune keeps the newest 10 releases, a named path and the newest candidate, and deletes the rest (38c check 3)", () => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), "prune-evidence-"));
  const outside = fs.mkdtempSync(path.join(os.tmpdir(), "prune-outside-"));
  try {
    const evidence = path.join(root, "logs", "evidence"), scratch = path.join(root, ".tmp"), candidates = path.join(root, "candidates");
    const old = Date.now() / 1000 - 30 * 24 * 3600;
    const make = (dir, name, file = false) => {
      const full = path.join(dir, name);
      if (file) fs.writeFileSync(full, "x"); else { fs.mkdirSync(full, { recursive: true }); fs.writeFileSync(path.join(full, "a.txt"), "x"); }
      fs.utimesSync(full, old, old);
      return full;
    };
    for (const dir of [evidence, scratch, candidates]) fs.mkdirSync(dir, { recursive: true });
    for (let n = 1; n <= 15; n++) {
      make(evidence, `apart-v1.0.${n}.json`, true);
      make(evidence, `rel-2.0.${100 + n}`);
      make(candidates, `v1.0.${n}`);
    }
    make(evidence, "old-named");
    make(scratch, "source-copy");
    fs.writeFileSync(path.join(outside, "keep.txt"), "his");
    fs.symlinkSync(outside, path.join(evidence, "rel-2.0.101", "link"), "junction");
    fs.utimesSync(path.join(evidence, "rel-2.0.101"), old, old);

    const plan = planPrune(root, {
      cutoff: { version: [1, 0, 6], order: [2, 0, 106], time: Date.now() - 10 * 24 * 3600 * 1000 },
      keepText: [{ name: "plan/items/x.md", text: "see logs\\evidence\\old-named for the capture" }],
      building: "v1.0.14",
    });
    const result = applyPrune(root, plan);
    const left = (dir) => fs.readdirSync(dir).sort();
    const expected = [...Array.from({ length: 10 }, (_, i) => `apart-v1.0.${i + 6}.json`), ...Array.from({ length: 10 }, (_, i) => `rel-2.0.${106 + i}`), "old-named"].sort();
    assert.deepEqual(left(evidence), expected);
    assert.deepEqual(left(scratch), []);
    assert.deepEqual(left(candidates), ["v1.0.14", "v1.0.15"]);
    assert.equal(result.failed, 0);
    assert.equal(fs.readFileSync(path.join(outside, "keep.txt"), "utf8"), "his", "a link inside a deleted folder is unlinked, never followed");
  } finally {
    fs.rmSync(root, { recursive: true, force: true });
    fs.rmSync(outside, { recursive: true, force: true });
  }
});
