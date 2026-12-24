import assert from "node:assert/strict";
import { createHash, generateKeyPairSync, verify } from "node:crypto";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import test from "node:test";
import { linuxTargets, pinnedKey, writeManifest } from "../tools/portable-release.mjs";
import { removeTreeWithinAllowedRoots } from "../tools/removal-guard.mjs";

test("a portable manifest names the exact asset and verifies only with the pinned key", () => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), "agentb-portable-"));
  try {
    const { privateKey, publicKey } = generateKeyPairSync("ed25519");
    const pinned = publicKey.export({ format: "der", type: "spki" }).subarray(-32).toString("hex");
    const asset = path.join(root, "asset");
    fs.writeFileSync(asset, "fixture asset");
    const signing = { tag: "v9.8.7", commit: "a".repeat(40), key: privateKey, pinned };
    for (const target of linuxTargets) {
      const [manifest, signature] = writeManifest(root, asset, target, signing);
      assert.equal(path.basename(manifest), `release-linux-${target.arch}-${target.kind}.json`);
      const body = fs.readFileSync(manifest);
      assert.ok(verify(null, body, publicKey, fs.readFileSync(signature)));
      assert.deepEqual(JSON.parse(body), { version: "v9.8.7", commit: "a".repeat(40), ...target, bytes: 13, sha256: createHash("sha256").update("fixture asset").digest("hex") });
    }
    const other = generateKeyPairSync("ed25519").privateKey;
    assert.throws(() => writeManifest(root, asset, linuxTargets[0], { ...signing, key: other }), /not the one pinned/);
  } finally { removeTreeWithinAllowedRoots(root, [os.tmpdir()], "portable manifest test cleanup"); }
});

test("every build pins one portable release key", () => {
  assert.match(pinnedKey(), /^[0-9a-f]{64}$/);
  assert.equal(pinnedKey('PortableReleaseKey string'), "");
});
