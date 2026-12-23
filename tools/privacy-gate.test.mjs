import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { test } from "node:test";
import { treeEntries } from "./privacy-gate.mjs";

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

test("one read of a commit returns every file exactly as git shows it", () => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), "agentb-tree-entries-"));
  const git = (...args) => execFileSync("git", ["-C", root, "-c", "core.autocrlf=false", "-c", "user.name=someone", "-c", "user.email=someone@example.org", ...args], { maxBuffer: 1 << 28 });
  try {
    git("init", "-q");
    const files = { "empty.txt": Buffer.alloc(0), "two lines.txt": Buffer.from("one\r\ntwo\n"), "sub/grün.md": Buffer.from("ü\n"), "raw.bin": Buffer.from([0, 255, 10, 13, 10, 128]), "tail.txt": Buffer.from("no newline") };
    for (const [name, bytes] of Object.entries(files)) { fs.mkdirSync(path.dirname(path.join(root, name)), { recursive: true }); fs.writeFileSync(path.join(root, name), bytes); }
    git("add", "-A"); git("commit", "-q", "-m", "files");
    const entries = treeEntries("HEAD", root);
    assert.deepEqual(entries.map(({ name }) => name).sort(), Object.keys(files).sort());
    for (const { name, text } of entries) assert.equal(text, files[name].toString("utf8"), name);
    assert.throws(() => treeEntries("no-such-ref", root));
  } finally { fs.rmSync(root, { recursive: true, force: true }); }
});
