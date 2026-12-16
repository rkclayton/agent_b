import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { test } from "node:test";

test("version resource privacy omits a protected publisher without displaying its name", (t) => {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), "agentb-privacy-resource-"));
  const list = path.join(directory, "excluded.txt");
  const protectedPublisher = "Fixture Publisher";
  fs.writeFileSync(list, `${protectedPublisher}\n`);
  t.after(() => {
    fs.unlinkSync(list);
    fs.rmdirSync(directory);
  });
  const script = path.join(import.meta.dirname, "privacy-gate.mjs");
  const check = (company) => spawnSync(process.execPath, [script, "--version-resource-company"], {
    input: company,
    encoding: "utf8",
    windowsHide: true,
    env: { ...process.env, AGENTB_CLIENT_TERMS: list },
  });

  const allowed = check("Agent_b");
  assert.equal(allowed.status, 0, allowed.stderr);
  const blocked = check(protectedPublisher);
  assert.equal(blocked.status, 3, blocked.stderr);
  assert.match(blocked.stdout, /publisher omitted/);
  assert.equal(`${blocked.stdout}${blocked.stderr}`.includes(protectedPublisher), false);
});
