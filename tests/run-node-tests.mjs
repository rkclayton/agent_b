#!/usr/bin/env node

import { spawnSync } from "node:child_process";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { gateArm, summarizeGate } from "./gate-result.mjs";
import { bindTestProcesses } from "../tools/test-process-job.mjs";

await bindTestProcesses();

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const roots = [path.join(root, "web", "js"), path.join(root, "tools"), path.join(root, "tests")];
// Comparative verifiers need their own workspace and the task's seeded files.
// Run them through the suite's red/green proof, never against the checkout.
const comparative = path.join(root, "tests", "comparative");
const manifest = JSON.parse(fs.readFileSync(path.join(comparative, "manifest.json"), "utf8"));
const fixtureTests = new Set(manifest.flatMap(task => (task.hidden || [])
  .filter(name => task.verifier.command === "node" && task.verifier.args.includes(name))
  .map(name => path.join(comparative, "hidden", task.id, name))));
const files = [];
function collect(directory) {
  for (const entry of fs.readdirSync(directory, { withFileTypes: true })) {
    const full = path.join(directory, entry.name);
    if (entry.isDirectory()) collect(full);
    else if (entry.name.endsWith(".test.mjs") && !fixtureTests.has(full)) files.push(full);
  }
}
for (const directory of roots) collect(directory);
files.sort();
const result = spawnSync(process.execPath, ["--test", ...files], { cwd: root, stdio: "inherit", windowsHide: true });
const proof = spawnSync(process.execPath, [path.join(comparative, "verify-fixtures.mjs")],
  { cwd: root, stdio: "inherit", windowsHide: true });
const status = (result.status ?? 1) || (proof.status ?? 1);
process.stdout.write(`${JSON.stringify(summarizeGate([gateArm("node", status === 0 ? "pass" : "product", `exit ${status}`)]))}\n`);
process.exit(status);
