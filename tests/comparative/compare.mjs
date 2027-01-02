// One command, two builds, the same jobs and the same model: one line saying better,
// worse, or no difference shown. Nothing here decides the verdict by opinion - a job is
// passed or failed by its verifier - and tokens and time are printed beside the line
// rather than inside it. It holds no release and stops nothing.
import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import { spawnSync } from "node:child_process";
import { fileURLToPath } from "node:url";
import { repoRoot, treeTag } from "./support.mjs";

const suiteRoot = path.dirname(fileURLToPath(import.meta.url));

function argumentsOf(argv) {
  const values = {};
  for (let index = 0; index < argv.length; index += 1) {
    if (!argv[index].startsWith("--")) continue;
    const key = argv[index].slice(2);
    const next = argv[index + 1];
    values[key] = next === undefined || next.startsWith("--") ? "true" : next;
    index += values[key] === "true" ? 0 : 1;
  }
  return values;
}

// A job counts in the verdict only if it can fail: the ten original one-line repairs are
// a check that the runner works and the current build passes all of them.
export const countsInVerdict = (task) => Boolean(task.kind);

// What still has to run. A trial that is already in the results is never run twice, which
// is what lets a comparison that stopped in the middle carry on where it stopped.
export function trialPlan({ tasks, forms, trials, done }) {
  const wanted = [];
  for (const task of tasks) {
    for (const form of forms) {
      for (let trial = 1; trial <= trials; trial += 1) {
        if (!done.has(`${task.id}/${form}/${trial}`)) wanted.push({ id: task.id, form, trial });
      }
    }
  }
  return wanted;
}

export function tableOf({ tasks, old: oldResults, new: newResults }) {
  const side = (results) => {
    const byTask = new Map();
    for (const result of results) {
      const row = byTask.get(result.task_id) || { passed: 0, trials: 0, tokens: 0, tool_calls: 0, tool_errors: 0, seconds: 0 };
      row.passed += result.pass ? 1 : 0;
      row.trials += 1;
      row.tokens += Number(result.tokens || 0);
      row.tool_calls += Number(result.tool_calls || 0);
      row.tool_errors += Number(result.tool_errors || 0);
      row.seconds += Math.round(Number(result.elapsed_ms || 0) / 1000);
      byTask.set(result.task_id, row);
    }
    return byTask;
  };
  const before = side(oldResults);
  const after = side(newResults);
  return tasks.map((task) => ({
    job: task.id,
    name: task.name,
    counts: countsInVerdict(task),
    passed_old: before.get(task.id)?.passed ?? 0,
    passed_new: after.get(task.id)?.passed ?? 0,
    trials: Math.max(before.get(task.id)?.trials || 0, after.get(task.id)?.trials || 0),
    tokens_old: before.get(task.id)?.tokens ?? 0,
    tokens_new: after.get(task.id)?.tokens ?? 0,
    calls_old: before.get(task.id)?.tool_calls ?? 0,
    calls_new: after.get(task.id)?.tool_calls ?? 0,
    errors_old: before.get(task.id)?.tool_errors ?? 0,
    errors_new: after.get(task.id)?.tool_errors ?? 0,
    seconds_old: before.get(task.id)?.seconds ?? 0,
    seconds_new: after.get(task.id)?.seconds ?? 0,
  }));
}

// A paired permutation test over the jobs: every way of calling each job's difference the
// other way round, and how often that moves as far as what was measured. Exact for the
// number of jobs this suite holds, so the same evidence always gives the same p.
export function verdictOf(rows) {
  const judged = rows.filter((row) => row.counts);
  const differences = judged.map((row) => row.passed_new - row.passed_old);
  const observed = differences.reduce((sum, one) => sum + one, 0);
  const flips = 2 ** differences.length;
  let asExtreme = 0;
  for (let mask = 0; mask < flips; mask += 1) {
    let total = 0;
    for (let index = 0; index < differences.length; index += 1) {
      total += mask & (1 << index) ? -differences[index] : differences[index];
    }
    if (Math.abs(total) >= Math.abs(observed)) asExtreme += 1;
  }
  const p = differences.length ? asExtreme / flips : 1;
  return {
    verdict: p < 0.05 && observed > 0 ? "better" : p < 0.05 && observed < 0 ? "worse" : "no difference shown",
    p: Number(p.toFixed(6)),
    difference: observed,
    jobs: differences.length,
    passed_old: judged.reduce((sum, row) => sum + row.passed_old, 0),
    passed_new: judged.reduce((sum, row) => sum + row.passed_new, 0),
    trials_old: judged.reduce((sum, row) => sum + row.trials, 0),
    trials_new: judged.reduce((sum, row) => sum + row.trials, 0),
  };
}

// The model and the server are part of the comparison. If either moved while it ran, the
// two sides were not measured in the same world and there is no verdict to report.
export function fingerprint(connectionFile) {
  const value = JSON.parse(fs.readFileSync(connectionFile, "utf8"));
  return JSON.stringify({ model: value.model, base_url: value.base_url, capabilities: value.capabilities || null });
}

function run(command, args, options = {}) {
  const result = spawnSync(command, args, { cwd: repoRoot, encoding: "utf8", windowsHide: true, maxBuffer: 64e6, ...options });
  if (result.status !== 0) throw new Error(`${command} ${args.join(" ")} failed: ${(result.stderr || result.stdout || "").slice(0, 500)}`);
  return result;
}

function checkoutFor(ref, directory) {
  if (ref === "tree" || ref === "this") return repoRoot;
  run("git.exe", ["worktree", "add", "--detach", directory, ref]);
  return directory;
}

function releaseCheckout(directory) {
  if (!fs.existsSync(directory)) return;
  // A linked worktree goes through the repository's own remover: plain
  // `git worktree remove` descends through junctions and empties their targets.
  run("powershell.exe", ["-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-File",
    path.join(repoRoot, "tools", "remove-worktree.ps1"), "-Path", directory]);
}

// A child process error can include the full command, profile and working paths.
// Keep the diagnosis in comparison.json and a single outcome in tracked history.
export function historyVerdict(failure, verdictLine) {
  return failure ? "no verdict, the run stopped (see local comparison.json)" : verdictLine;
}

const args = argumentsOf(process.argv.slice(2));
const invokedDirectly = process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url);
if (invokedDirectly) {
  const trials = Number(args.trials || 3);
  assert.ok(Number.isInteger(trials) && trials >= 3, `--trials must be a whole number of at least 3, it is ${args.trials}`);
  const forms = args.form === "both" ? ["terse", "prose"] : [args.form || "terse"];
  const oldRef = args.old || treeTag(repoRoot).tag;
  const newRef = args.new || "tree";
  const evidenceRoot = path.resolve(args.evidence || path.join(repoRoot, ".tmp", "comparative", `compare-${new Date().toISOString().slice(0, 10)}`));
  fs.mkdirSync(evidenceRoot, { recursive: true });
  const manifest = JSON.parse(fs.readFileSync(path.join(suiteRoot, "manifest.json"), "utf8"));
  const chosen = args.jobs ? manifest.filter((task) => args.jobs.split(",").includes(task.id)) : manifest;
  assert.ok(chosen.length === (args.jobs ? args.jobs.split(",").length : manifest.length), `--jobs names a job the suite does not hold: ${args.jobs}`);
  const tasks = chosen;
  assert.ok(tasks.some(countsInVerdict), "the comparison has no jobs that can fail; the ten originals do not count in a verdict");

  const sides = { old: { ref: oldRef }, new: { ref: newRef } };
  const worktrees = path.join(repoRoot, ".tmp", "comparative", "worktrees");
  const results = { old: [], new: [] };
  const fingerprints = { old: [], new: [] };
  let failure = "";
  try {
    for (const [side, entry] of Object.entries(sides)) {
      entry.root = checkoutFor(entry.ref, path.join(worktrees, side));
      fs.mkdirSync(path.join(evidenceRoot, side), { recursive: true });
      entry.resultsFile = path.join(evidenceRoot, side, "results.jsonl");
    }
    // Job by job, the two builds in turn, so a server that drifts during a long run moves
    // both sides and not the whole of one.
    for (const task of tasks) {
      for (const [side, entry] of Object.entries(sides)) {
        const done = fs.existsSync(entry.resultsFile)
          ? new Set(fs.readFileSync(entry.resultsFile, "utf8").split(/\r?\n/).filter(Boolean).map((line) => {
            const result = JSON.parse(line);
            return `${result.task_id}/${result.form}/${result.trial}`;
          }))
          : new Set();
        const planned = trialPlan({ tasks: [task], forms, trials: countsInVerdict(task) ? trials : 1, done });
        if (!planned.length) continue;
        const child = run(process.execPath, [path.join(suiteRoot, "run-suite.mjs"),
          "--task", task.id, "--form", forms.join(","), "--trials", String(countsInVerdict(task) ? trials : 1),
          ...(args.connection ? ["--connection", args.connection] : []),
          ...(args["source-config"] ? ["--source-config", args["source-config"]] : []),
          "--evidence", path.join(evidenceRoot, side),
          ...(entry.root === repoRoot ? [] : ["--build-tree", entry.root]),
        ], { timeout: Number(args["side-timeout-ms"] || 4_200_000) });
        process.stdout.write(child.stdout);
      }
    }
    for (const [side, entry] of Object.entries(sides)) {
      results[side] = fs.existsSync(entry.resultsFile)
        ? fs.readFileSync(entry.resultsFile, "utf8").split(/\r?\n/).filter(Boolean).map((line) => JSON.parse(line)) : [];
      const connectionFile = path.join(evidenceRoot, side, "connection.json");
      if (fs.existsSync(connectionFile)) fingerprints[side].push(fingerprint(connectionFile));
    }
  } catch (error) {
    failure = String(error.message || error).slice(0, 400);
  } finally {
    for (const entry of Object.values(sides)) if (entry.root && entry.root !== repoRoot) releaseCheckout(entry.root);
  }

  const rows = tableOf({ tasks, old: results.old, new: results.new });
  const statistic = verdictOf(rows);
  const same = new Set(fingerprints.old).size <= 1 && new Set(fingerprints.new).size <= 1
    && (!fingerprints.old.length || !fingerprints.new.length || fingerprints.old[0] === fingerprints.new[0]);
  // Only the jobs that carry the verdict need the full set of trials; a runner check that
  // did not get to run is a line in the table, not a reason to withhold a verdict.
  const missing = rows.filter((row) => row.counts && row.trials < trials * 2 * forms.length).length;
  const verdictLine = failure ? `no verdict, the run stopped: ${failure}`
    : !same ? "no verdict, the model or the server changed while the comparison ran"
      : missing ? `no verdict, ${missing} job(s) have fewer than ${trials * 2} trials`
        : statistic.verdict;

  const header = "| job | passed old | passed new | tokens | calls | errors | seconds |";
  const lines = rows.map((row) => `| ${row.job}${row.counts ? "" : " (runner check)"} | ${row.passed_old}/${row.trials} | ${row.passed_new}/${row.trials} | ${row.tokens_old}/${row.tokens_new} | ${row.calls_old}/${row.calls_new} | ${row.errors_old}/${row.errors_new} | ${row.seconds_old}/${row.seconds_new} |`);
  const shouted = /^(better|worse|no difference shown)$/.test(verdictLine) ? verdictLine.toUpperCase() : verdictLine;
  process.stdout.write(`${header}\n| --- | --- | --- | --- | --- | --- | --- |\n${lines.join("\n")}\n`);
  process.stdout.write(`${shouted} - ${statistic.jobs} jobs, passed ${statistic.passed_new}/${statistic.trials_new} against ${statistic.passed_old}/${statistic.trials_old}, p=${statistic.p}\n`);
  writeFileSyncSafe(path.join(evidenceRoot, "comparison.json"), `${JSON.stringify({ date: new Date().toISOString(), old: oldRef, new: newRef, trials, forms, sides: Object.fromEntries(Object.entries(sides).map(([key, entry]) => [key, { ref: entry.ref, root: entry.root }])), fingerprints, verdict: verdictLine, statistic, failure, rows }, null, 2)}\n`);

  // Every comparison adds one row here, including ones that stopped, so a quiet stretch is
  // visible as what it is.
  const history = path.join(suiteRoot, "RESULTS.md");
  if (!fs.existsSync(history)) {
    fs.writeFileSync(history, "# What the comparison has said\n\n| date | old | new | model | passed old | passed new | verdict |\n| --- | --- | --- | --- | --- | --- | --- |\n", "utf8");
  }
  const model = results.new[0]?.model || results.old[0]?.model || "unknown";
  fs.appendFileSync(history, `| ${new Date().toISOString().slice(0, 10)} | ${oldRef} | ${newRef} | ${model} | ${statistic.passed_old}/${statistic.trials_old} | ${statistic.passed_new}/${statistic.trials_new} | ${historyVerdict(failure, verdictLine)} |\n`, "utf8");
  process.exit(failure || verdictLine === "no verdict, the model or the server changed while the comparison ran" ? 1 : 0);
}

function writeFileSyncSafe(target, content) {
  fs.mkdirSync(path.dirname(target), { recursive: true });
  fs.writeFileSync(target, content, "utf8");
}
