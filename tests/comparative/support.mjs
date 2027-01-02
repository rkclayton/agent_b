// Shared lookups for the comparative suite. Everything here answers a question the
// runner used to answer with a hard-coded word: where Go is, which build this tree
// is, which connection the operator means.
import fs from "node:fs";
import path from "node:path";
import { spawnSync } from "node:child_process";
import { fileURLToPath } from "node:url";

export const suiteRoot = path.dirname(fileURLToPath(import.meta.url));
export const repoRoot = path.resolve(suiteRoot, "..", "..");

// Go: what the run was told, then this tree's cached toolchain, then the build
// machine's install the other release tools already use, then whatever is on PATH.
// A suite that names one machine's folder can only ever run on that machine, so
// every candidate can be overridden and the version go.mod asks for decides.
export function goMinimum(root = repoRoot) {
  const mod = fs.readFileSync(path.join(root, "go.mod"), "utf8");
  const wanted = mod.match(/^toolchain go(\d+)\.(\d+)(?:\.(\d+))?$/m) || mod.match(/^go (\d+)\.(\d+)(?:\.(\d+))?$/m);
  return wanted ? [Number(wanted[1]), Number(wanted[2]), Number(wanted[3] || 0)] : null;
}

function goVersion(binary) {
  const probe = spawnSync(binary, ["version"], { encoding: "utf8", windowsHide: true });
  if (probe.status !== 0) return null;
  const found = (probe.stdout || "").match(/go(\d+)\.(\d+)(?:\.(\d+))?/);
  return found ? [Number(found[1]), Number(found[2]), Number(found[3] || 0)] : null;
}

const atLeast = (version, minimum) => !minimum || version[0] > minimum[0]
  || (version[0] === minimum[0] && (version[1] > minimum[1] || (version[1] === minimum[1] && version[2] >= minimum[2])));

export function goCandidates(root = repoRoot) {
  const binary = process.platform === "win32" ? "go.exe" : "go";
  const candidates = [];
  if (process.env.AGENTB_GO) candidates.push({ from: "AGENTB_GO", file: process.env.AGENTB_GO });
  candidates.push({ from: "this tree's toolchain", file: path.join(root, ".tools", "go", "bin", binary) });
  // The same fallback tools/health-line.mjs and tools/portable-release.mjs use.
  candidates.push({ from: "the build machine's install", file: process.env.AGENTB_BUILD_GO || (process.platform === "win32" ? "C:\\Go\\bin\\go.exe" : "/usr/local/go/bin/go") });
  candidates.push({ from: "PATH", file: "go" });
  return candidates;
}

export function goExecutable(root = repoRoot) {
  const minimum = goMinimum(root);
  const tried = [];
  for (const candidate of goCandidates(root)) {
    const onPath = candidate.file === "go";
    if (!onPath && !fs.existsSync(candidate.file)) { tried.push(`${candidate.from}: absent`); continue; }
    const version = goVersion(onPath ? "go" : candidate.file);
    if (!version) { tried.push(`${candidate.from}: ${candidate.file} does not answer go version`); continue; }
    if (!atLeast(version, minimum)) { tried.push(`${candidate.from}: ${candidate.file} is go${version.join(".")}, need go${minimum.join(".")}`); continue; }
    return onPath ? "go" : candidate.file;
  }
  throw new Error(`no Go executable at least go${(minimum || ["?", "?"]).join(".")}. Tried: ${tried.join("; ")}. Set AGENTB_GO to the go binary to use.`);
}

// The build under test is the build in the tree, so the tag comes from the tree.
export function treeTag(root = repoRoot) {
  const points = spawnSync("git", ["tag", "--points-at", "HEAD"], { cwd: root, encoding: "utf8", windowsHide: true });
  const tagged = (points.stdout || "").split(/\r?\n/).map((line) => line.trim()).filter((line) => /^v\d+\.\d+\.\d+$/.test(line)).sort();
  if (tagged.length) return { tag: tagged.at(-1), exact: true };
  const described = spawnSync("git", ["describe", "--tags", "--abbrev=0"], { cwd: root, encoding: "utf8", windowsHide: true });
  const last = (described.stdout || "").trim();
  if (described.status === 0 && /^v\d+\.\d+\.\d+$/.test(last)) return { tag: last, exact: false };
  const commit = spawnSync("git", ["rev-parse", "--short", "HEAD"], { cwd: root, encoding: "utf8", windowsHide: true });
  return { tag: `commit:${(commit.stdout || "").trim() || "unknown"}`, exact: false };
}

// A connection is named the way the operator sees it: its id or its label.
export function findConnection(config, name) {
  const connections = Array.isArray(config?.connections) ? config.connections : [];
  const wanted = String(name || "").trim();
  if (!wanted) return { connection: defaultConnection(config), named: false };
  const byId = connections.find((connection) => connection.id === wanted);
  if (byId) return { connection: byId, named: true };
  const byLabel = connections.find((connection) => String(connection.label || "").toLowerCase() === wanted.toLowerCase());
  if (byLabel) return { connection: byLabel, named: true };
  return { connection: undefined, named: true };
}

// With no name given, the connection the operator's own default agent uses.
export function defaultConnection(config) {
  const connections = Array.isArray(config?.connections) ? config.connections : [];
  const agent = (Array.isArray(config?.agents) ? config.agents : []).find((item) => item?.default) || (config?.agents || [])[0];
  const byAgent = agent?.b ? connections.find((connection) => connection.id === agent.b) : undefined;
  return byAgent || connections.find((connection) => connection.default) || connections[0];
}

export function connectionNames(config) {
  return (Array.isArray(config?.connections) ? config.connections : [])
    .map((connection) => `${connection.label || "(no label)"} [${connection.id}]`).join(", ") || "none";
}

// The tools an agent gets when nothing narrowed it. It is written once, in Go, so
// the suite reads it from the tree it is measuring rather than keeping a list that
// quietly falls behind. An agent with an empty toolset is an agent with no tools:
// internal/session/registry.go turns every switch off and starts from the names
// the agent names, so a config that names none offers the model nothing at all.
export function fullToolset(root = repoRoot) {
  const source = fs.readFileSync(path.join(root, "internal", "config", "types.go"), "utf8");
  const body = source.match(/func FullToolset\(\) \[\]string \{\s*return \[\]string\s*(\{[^}]*\})/s);
  if (!body) throw new Error("FullToolset() was not found in internal/config/types.go; the suite cannot say what the build offers");
  const names = [...body[1].matchAll(/"([^"]+)"/g)].map((match) => match[1]);
  if (names.length < 13) throw new Error(`FullToolset() parsed to ${names.length} tools; the reading is wrong`);
  return names;
}

// A job's workspace is the tree before the fix. The ten originals share one seed
// tree; a job whose work is somewhere else - a folder of messy CSV, a tree reduced
// from this repo's own history - brings its own, so the runner and the model-free
// proof cannot disagree about what the person was handed.
export function taskSeed(suiteRoot, task) {
  return path.join(suiteRoot, task.seed || path.join("fixture", "seed"));
}

// The test that judges a Part 2 job is not in the workspace while the model works.
// It is copied in afterwards, which is why the proof and the runner share this one
// function: a job proved with its test visible is not the job being run.
export function writeHiddenTests(suiteRoot, task, workspace) {
  for (const relative of task.hidden || []) {
    const target = path.join(workspace, relative);
    fs.mkdirSync(path.dirname(target), { recursive: true });
    fs.copyFileSync(path.join(suiteRoot, "hidden", task.id, relative), target);
  }
}

// The build's own defaults, from the tree being measured. The Go test
// TestHarnessExampleShipsBoundaryOnlyIndependentlyOfDefaults keeps this file at
// the shipped config version, so it cannot go stale the way a copy in a test can.
export function shippedConfig(root = repoRoot) {
  const file = path.join(root, "harness.example.json");
  return { file, config: JSON.parse(fs.readFileSync(file, "utf8")) };
}
