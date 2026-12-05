import assert from "node:assert/strict";
import { mkdir, mkdtemp, readdir, utimes, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { removeTreeWithinAllowedRoots } from "./removal-guard.mjs";
import { pruneTestScratch } from "./test-scratch.mjs";

test("managed scratch prunes expired and over-quota data while writers and evidence survive", async () => {
  const root = await mkdtemp(join(tmpdir(), "agentb-test-scratch-fixture-"));
  try {
    const now = Date.now();
    async function fixture(name, age, pid) {
      const directory = join(root, name);
      await mkdir(directory);
      await writeFile(join(directory, "writer.json"), JSON.stringify({ version: 1, parent: pid }));
      await writeFile(join(directory, "log.jsonl"), "0123456789");
      await utimes(directory, (now - age) / 1000, (now - age) / 1000);
    }
    await fixture("run-aaa111", 60_000, 4);
    await fixture("run-aaa222", 40_000, 5);
    await fixture("run-aaa333", 35_000, 5);
    await fixture("run-aaa444", 30_000, 5);
    await fixture("release-evidence", 60_000, 4);
    await mkdir(join(root, "run-aaa555"));
    await writeFile(join(root, "run-aaa555", "independent.txt"), "user fixture");
    const passes = { now, age: 50_000, limit: 42, writerAlive: (pid) => pid === 9 };
    // A live writer is explicitly identified rather than inferred from size.
    await writeFile(join(root, "run-aaa333", "writer.json"), JSON.stringify({ version: 1, child: 9 }));
    assert.equal(await pruneTestScratch(root, passes), 10 + Buffer.byteLength(JSON.stringify({ version: 1, parent: 5 })));
    const expected = ["release-evidence", "run-aaa333", "run-aaa444", "run-aaa555"];
    assert.deepEqual((await readdir(root)).sort(), expected);
    await pruneTestScratch(root, passes);
    assert.deepEqual((await readdir(root)).sort(), expected);
  } finally {
    removeTreeWithinAllowedRoots(root, [tmpdir()], "test scratch fixture cleanup");
  }
});
