import assert from "node:assert/strict";
import crypto from "node:crypto";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { spawnSync } from "node:child_process";
import { fileURLToPath } from "node:url";
import { removeTreeWithinAllowedRoots } from "../../tools/removal-guard.mjs";
import { goExecutable, repoRoot } from "./support.mjs";

const suiteRoot = path.dirname(fileURLToPath(import.meta.url));
const seedRoot = path.join(suiteRoot, "fixture", "seed");
const manifest = JSON.parse(fs.readFileSync(path.join(suiteRoot, "manifest.json"), "utf8"));
const go = goExecutable(repoRoot);

function filesBelow(root) {
  const found = [];
  function walk(directory) {
    for (const entry of fs.readdirSync(directory, { withFileTypes: true })) {
      const absolute = path.join(directory, entry.name);
      if (entry.isDirectory()) walk(absolute);
      else found.push(path.relative(root, absolute).replaceAll("\\", "/"));
    }
  }
  walk(root);
  return found.sort();
}

function treeHash(root) {
  const hash = crypto.createHash("sha256");
  for (const relative of filesBelow(root)) {
    hash.update(relative);
    hash.update("\0");
    hash.update(fs.readFileSync(path.join(root, relative)));
    hash.update("\0");
  }
  return hash.digest("hex");
}

function runVerifier(task, cwd) {
  const executable = task.verifier.command === "go" ? go : task.verifier.command;
  // A verifier that never returns is a verifier that fails: the proof cannot be
  // wedged by a job whose broken code waits forever.
  return spawnSync(executable, task.verifier.args, { cwd, encoding: "utf8", windowsHide: true, timeout: 120_000, killSignal: "SIGKILL" });
}

function normalize(value) {
  return value.toLowerCase().replaceAll("`", "").replace(/[^a-z0-9./^-]+/g, " ").trim();
}

function factTokens(value) {
  const stop = new Set(["a", "an", "and", "at", "do", "for", "in", "is", "not", "of", "or", "the", "to"]);
  return normalize(value).split(/\s+/).map((token) => token.replace(/[.,]+$/, "")).filter((token) => token && !stop.has(token)).map((token) => {
    if (token === "passes") return "pass";
    return token.length > 4 && token.endsWith("s") ? token.slice(0, -1) : token;
  });
}

function seedOf(task) {
  // The ten original jobs share one seed tree. A job whose work is elsewhere — a
  // folder of messy CSV, a tree carved from this repo's own history — brings its own.
  return task.seed ? path.join(suiteRoot, task.seed) : seedRoot;
}

function writeHidden(task, worktree) {
  // Part 2: the test that judges the job is not in the workspace while the model
  // works. It arrives afterwards, so the answer cannot be read out of the test.
  for (const relative of task.hidden || []) {
    const from = path.join(suiteRoot, "hidden", task.id, relative);
    const to = path.join(worktree, relative);
    fs.mkdirSync(path.dirname(to), { recursive: true });
    fs.copyFileSync(from, to);
  }
}

assert.ok(manifest.length >= 10, `the suite must hold the ten original jobs, it holds ${manifest.length}`);
assert.equal(new Set(manifest.map((task) => task.id)).size, manifest.length, "task ids must be unique");
// goExecutable may resolve through PATH without returning an absolute path.
const probe = spawnSync(go, ["version"], { encoding: "utf8", windowsHide: true });
assert.equal(probe.status, 0, `Go executable failed: ${go}: ${probe.error || probe.stderr}`);
const baselineHash = treeHash(seedRoot);

for (const task of manifest) {
  assert.ok(task.id && task.name && task.source, `${task.id || "task"}: incomplete identity`);
  assert.ok(Array.isArray(task.named_paths) && task.named_paths.length > 0, `${task.id}: named_paths is empty`);
  const seed = seedOf(task);
  assert.ok(fs.existsSync(seed), `${task.id}: seed tree is missing: ${seed}`);
  for (const relative of task.hidden || []) {
    assert.ok(fs.existsSync(path.join(suiteRoot, "hidden", task.id, relative)), `${task.id}: its hidden test is missing: hidden/${task.id}/${relative}`);
    assert.ok(/(^|\/)(test|tests|verifier)(\/|$)/i.test(relative) || /\.test\.mjs$/.test(relative), `${task.id}: a hidden file must be a test, not something the run could use: ${relative}`);
  }

  const oracle = path.join(suiteRoot, task.oracle);
  const diff = fs.readFileSync(oracle, "utf8");
  const changed = [...diff.matchAll(/^\+\+\+ b\/(.+)$/gm)].map((match) => match[1]);
  assert.deepEqual(changed.slice().sort(), task.named_paths.slice().sort(), `${task.id}: oracle must touch exactly named_paths`);
  assert.ok(!changed.some((relative) => /(^|\/)(test|tests|verifier)(\/|$)/i.test(relative)), `${task.id}: oracle edits a test or verifier`);

  if (task.kind) {
    // Part 2 briefs say what a person would type, in two registers, and nothing
    // about how to work. The label-parity rule below belongs to the ten originals.
    for (const form of ["terse", "prose"]) {
      const brief = fs.readFileSync(path.join(suiteRoot, "briefs", task.id, `${form}.txt`), "utf8").trim();
      assert.ok(brief.length > 40, `${task.id}/${form}: a brief a person would type is not ${brief.length} characters`);
      assert.ok(!/(fix|patch|change) (the|in) |function |func |const |=>/.test(brief), `${task.id}/${form}: a brief names code, not a symptom`);
    }
  } else {
    const terse = fs.readFileSync(path.join(suiteRoot, "briefs", task.id, "terse.txt"), "utf8");
    const prose = fs.readFileSync(path.join(suiteRoot, "briefs", task.id, "prose.txt"), "utf8");
    const terseFacts = Object.fromEntries(terse.trim().split(/\r?\n/).map((line) => {
      const split = line.indexOf(":");
      assert.ok(split > 0, `${task.id}: malformed terse brief line`);
      return [line.slice(0, split), line.slice(split + 1).trim()];
    }));
    assert.deepEqual(Object.keys(terseFacts), ["intent", "do", "accept", "not", "after"], `${task.id}: terse fact labels changed`);
    const proseTokens = new Set(factTokens(prose));
    for (const fact of Object.values(terseFacts)) {
      const missing = factTokens(fact).filter((token) => !proseTokens.has(token));
      assert.deepEqual(missing, [], `${task.id}: prose omits terse fact tokens from: ${fact}`);
    }
  }

  const temporary = fs.mkdtempSync(path.join(os.tmpdir(), `agentb-comparative-${task.id}-`));
  const worktree = path.join(temporary, "worktree");
  try {
    fs.cpSync(seed, worktree, { recursive: true });
    if (!task.seed) assert.equal(treeHash(worktree), baselineHash, `${task.id}: seed copy is not byte-identical`);
    writeHidden(task, worktree);
    const before = runVerifier(task, worktree);
    assert.notEqual(before.status, 0, `${task.id}: seeded verifier must fail`);

    const apply = spawnSync("git", ["apply", "--unidiff-zero", "--whitespace=nowarn", oracle], { cwd: worktree, encoding: "utf8", windowsHide: true });
    assert.equal(apply.status, 0, `${task.id}: oracle did not apply\n${apply.stderr}`);
    const after = runVerifier(task, worktree);
    assert.equal(after.status, 0, `${task.id}: oracle verifier failed\n${after.stdout || ""}\n${after.stderr || ""}`);
  } finally {
    removeTreeWithinAllowedRoots(temporary, [os.tmpdir()], "comparative fixture cleanup");
  }
  process.stdout.write(`PASS ${task.id}${task.kind ? ` (${task.kind})` : ""}\n`);
}

process.stdout.write(`PASS comparative fixture proof (${manifest.length} tasks, seed ${baselineHash})\n`);
