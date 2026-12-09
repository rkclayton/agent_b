#!/usr/bin/env node
// Item 369: after a MINOR or MAJOR release is published, the released build reads that release's
// changed source on a model and the findings are filed in plan/review/ (never tracked). It is never
// a gate: every ending is one line and exit 0.
//
//   node tools/self-review.mjs --tag v1.61.0 [--kind MINOR] [--since v1.60.0]
//   node tools/self-review.mjs --calibrate [--runs 3] [--app candidates/v1.60.160]
//
// The model is the operator's installed connection that REAL MODEL ALLOWED names, read only, or a
// stand-in given with --model-url/--model-name. Its name and address are never written anywhere.

import { spawn, spawnSync } from "node:child_process";
import { existsSync } from "node:fs";
import { appendFile, mkdir, mkdtemp, readdir, readFile, rm, writeFile } from "node:fs/promises";
import { createServer } from "node:net";
import { homedir, tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

export const repository = resolve(dirname(fileURLToPath(import.meta.url)), "..");
export const allowanceSeconds = 20 * 60;
export const calibration = { tag: "v1.60.158", files: ["internal/tools/service_batch.go", "internal/tools/service_aggregate.go"] };
export const modelLabel = "operator-model-a";
// read_file's own default and largest window in a build that sets neither
const readDefault = 16384, readMax = 65536;
const sourceExtensions = /\.(go|mjs|js|ps1|css|html)$/;
const testFile = /(_test\.go|\.test\.mjs|\.spec\.mjs)$|^tests\/|\/testdata\//;

// The words given to the model: short, fixed, no name of a model, tool or vendor.
export function reviewPrompt(tag, files) {
  return [
    `Review these files from release ${tag}: ${files.join(", ")}.`,
    "Read each one whole with read_file, using offset and limit until more is false. You may read other files in this folder; change nothing.",
    "Report only places where this code can report something false, lose or change data, or do two things at once that must not happen.",
    "For each, one line: FINDING: <file>:<line> | what happens | the smallest test that would fail.",
    "For a file with none, one line: NONE: <file>. End with END OF REVIEW.",
  ].join("\n");
}

// What a release reviews: every changed non-test source file since the previous MINOR or MAJOR
// release, largest change first.
export function shouldReview(kind) {
  return kind === "MINOR" || kind === "MAJOR";
}

export function previousMinor(tag, tags) {
  const parse = (value) => value.match(/^v(\d+)\.(\d+)\.(\d+)$/)?.slice(1).map(Number);
  const own = parse(tag);
  if (!own) return "";
  const older = tags.map((value) => [value, parse(value)]).filter(([, parts]) => parts && parts[2] === 0)
    .filter(([, parts]) => parts[0] < own[0] || (parts[0] === own[0] && parts[1] < own[1]) || (parts[0] === own[0] && parts[1] === own[1] && parts[2] < own[2]));
  older.sort((a, b) => b[1][0] - a[1][0] || b[1][1] - a[1][1]);
  return older[0]?.[0] || "";
}

function git(args) {
  const result = spawnSync("git", args, { cwd: repository, encoding: "utf8", maxBuffer: 64 << 20, windowsHide: true });
  if (result.status !== 0) throw new Error(`git ${args[0]} failed`);
  return result.stdout;
}

export function changedSources(since, tag) {
  const out = [];
  for (const line of git(["diff", "--numstat", since, tag]).split("\n").filter(Boolean)) {
    const [added, removed, path] = line.split("\t");
    if (!sourceExtensions.test(path) || testFile.test(path) || added === "-") continue;
    const exists = spawnSync("git", ["cat-file", "-e", `${tag}:${path}`], { cwd: repository, windowsHide: true }).status === 0;
    if (exists) out.push({ path, changed: Number(added) + Number(removed) });
  }
  return out.sort((a, b) => b.changed - a.changed || a.path.localeCompare(b.path));
}

// The files given are the largest changes that fit a share of the model's window; the rest are
// named as not read.
export function chooseFiles(files, sizes, tokenBudget) {
  const given = [], left = [];
  let used = 0;
  for (const file of files) {
    const tokens = Math.ceil((sizes[file.path] || 0) / 4);
    if (used + tokens <= tokenBudget) { given.push(file.path); used += tokens; } else left.push(file.path);
  }
  return { given, left };
}

// The run as the journal recorded it, judged without trusting the reviewer: which given files reached
// the model whole, what of the product failed during the review, and how the run ended.
export function assessRun({ files, sizes, contents = {}, events, answer, stoppedEarly = "" }) {
  const calls = new Map(), coverage = Object.fromEntries(files.map((file) => [file, []]));
  const faults = [], problems = {};
  let compactions = 0, toolCalls = 0, toolFailures = 0, ended = "", tokens = 0;
  const lastRead = {};
  for (const event of events) {
    const data = event.data || {};
    if (event.type === "tool.call") calls.set(data.call_id, data);
    if (event.type === "model.response") tokens += Number(data.prompt_tokens || data.usage?.prompt_tokens || 0) + Number(data.completion_tokens || data.usage?.completion_tokens || 0);
    if (event.type === "compaction.summary") {
      compactions++;
      faults.push("compaction");
      for (const file of files) if (lastRead[file]) problems[file] ||= "dropped by a compaction";
    }
    if (event.type === "run.stopped") ended = String(data.reason || data.stop_reason || "");
    if (event.type !== "tool.result") continue;
    toolCalls++;
    const call = calls.get(data.call_id) || {};
    const args = call.args || call.arguments || {};
    const file = matchFile(files, String(args.path || ""));
    if (!data.ok) {
      toolFailures++;
      faults.push(`tool failed: ${data.class || "unknown"}`);
      continue;
    }
    if (data.result_too_large) {
      faults.push("tool result cut");
      if (file) problems[file] ||= "cut on read";
      continue;
    }
    if (file && data.name === "read_file") {
      coverage[file].push(...readRanges(args, contents[file] || ""));
      lastRead[file] = true;
      if (problems[file] === "dropped by a compaction") delete problems[file];
    }
  }
  if (stoppedEarly) faults.push(`stopped: ${stoppedEarly}`);
  const read = {};
  for (const file of files) {
    const whole = covers(coverage[file], sizes[file] || 0);
    read[file] = problems[file] || (whole ? "whole" : coverage[file].length ? "partly read" : "not read");
  }
  const normal = !stoppedEarly && (ended === "" || /done|complete|finished|end_turn|stop$/i.test(ended)) && /END OF REVIEW/.test(answer || "");
  if (!stoppedEarly && !normal) faults.push(answer ? "the run did not end normally" : "empty answer");
  const findings = String(answer || "").split(/\r?\n/).map((line) => line.trim()).filter((line) => /^FINDING:/i.test(line));
  const complete = normal && files.every((file) => read[file] === "whole");
  return { read, findings, faults, complete, compactions, toolCalls, toolFailures, tokens, ended: stoppedEarly || ended || (answer ? "answered" : "no answer") };
}

function matchFile(files, path) {
  const clean = path.replaceAll("\\", "/").replace(/^\.\//, "");
  return files.find((file) => clean === file || clean.endsWith("/" + file)) || "";
}

// Byte ranges a read_file call returned, from its arguments: offset/limit, line/lines, or windows.
export function readRanges(args, content) {
  const windows = Array.isArray(args.windows) ? args.windows : [args];
  const lineStarts = [0];
  for (let index = 0; index < content.length; index++) if (content[index] === "\n") lineStarts.push(index + 1);
  return windows.map((window) => {
    if (window.line !== undefined) {
      const first = Math.max(1, Number(window.line)), count = Number(window.lines || 200);
      const start = lineStarts[first - 1] ?? content.length;
      const end = lineStarts[first - 1 + count] ?? Buffer.byteLength(content);
      return [start, end];
    }
    const start = Math.max(0, Number(window.offset || 1) - 1);
    return [start, start + Math.min(Number(window.limit || readDefault), readMax)];
  });
}

function covers(ranges, size) {
  if (size === 0) return ranges.length > 0;
  let reached = 0;
  for (const [start, end] of [...ranges].sort((a, b) => a[0] - b[0])) {
    if (start > reached) return false;
    reached = Math.max(reached, end);
  }
  return reached >= size;
}

// The five faults of item 368 at v1.60.158, matched by what a finding says. The worker reads each
// match in the report; a match here is not a confirmation.
export const knownFaults = [
  { name: "a dropped body counts as complete", match: /omit|not kept|dropp|2 ?mib|batchMaxBodyBytes|body limit|size limit/i },
  { name: "a resume mixes two requests", match: /resume[^|]*(path|query|pag|request|filter)|(path|query)[^|]*resume/i },
  { name: "numbers decoded as float64", match: /float64|precision|2\^53|usenumber|large (numeric|number|integer|id)/i },
  { name: "a resume passes the size limit", match: /bytes := 0|byte (counter|count)|carried|resume[^|]*(limit|cap|bytes)/i },
  { name: "a cancel races a worker", match: /race|dispatch|slot|concurren/i },
];

export function scoreCalibration(findings) {
  const found = knownFaults.map((fault) => findings.some((line) => fault.match.test(line)));
  const others = findings.filter((line) => !knownFaults.some((fault) => fault.match.test(line)));
  return { found: found.filter(Boolean).length, each: found, others };
}

export function compareBaseline(row, baseline) {
  if (!row.read_whole) return { compared: false, words: "not compared: the files were not read whole" };
  // a run that was stopped or did not read the files whole is no baseline
  const scores = baseline.filter((one) => one.read_whole && !(one.faults || []).some((fault) => fault.startsWith("stopped"))).map((one) => one.found);
  if (!scores.length) return { compared: false, words: "no baseline yet" };
  const low = Math.min(...scores), high = Math.max(...scores);
  const lower = row.found < low;
  return { compared: true, lower, words: `calibration: ${row.found} of 5 (baseline ${low} to ${high})${lower ? " — lower than baseline" : ""}` };
}

export function recordText({ release, files, notRead = [], sizes, assessed, seconds, error = "" }) {
  const count = error ? `self-review: did not run: ${error}`
    : assessed.complete ? `self-review: ${assessed.findings.length} findings`
      : `self-review: incomplete (${incompleteReason(assessed)}); ${assessed.findings.length} findings in what was read`;
  const lines = [count, "", `release: ${release}`, `model: ${modelLabel}`, `seconds: ${seconds}`, `tokens: ${assessed?.tokens ?? 0}`, ""];
  lines.push("## Files given", "");
  for (const file of files) lines.push(`- ${file} (${sizes[file] || 0} bytes): ${assessed?.read[file] || "not read"}`);
  for (const file of notRead) lines.push(`- ${file}: not given (past the allowance)`);
  lines.push("", "## Run", "", `- ended: ${assessed?.ended || error}`, `- tool calls: ${assessed?.toolCalls ?? 0}, failed: ${assessed?.toolFailures ?? 0}`, `- compactions: ${assessed?.compactions ?? 0}`);
  lines.push("", "## Findings (claims, none confirmed)", "");
  if (assessed?.findings.length) lines.push(...assessed.findings.map((line) => `- ${line}`));
  else if (assessed?.complete) lines.push("0 findings");
  else lines.push("none in what was read");
  lines.push("", "## Faults of the reviewer", "");
  lines.push(...(assessed?.faults.length ? assessed.faults.map((fault) => `- ${fault}`) : ["- none seen"]));
  return lines.join("\n") + "\n";
}

function incompleteReason(assessed) {
  const files = Object.entries(assessed.read).filter(([, state]) => state !== "whole").map(([file, state]) => `${file} ${state}`);
  return [...files, assessed.ended && !/answered|done|complete/i.test(assessed.ended) ? `run ${assessed.ended}` : ""].filter(Boolean).join("; ") || "the run did not end normally";
}

// The operator's installed connection that REAL MODEL ALLOWED names, read only and never printed. Which
// one is named by its id in review-connection.txt in the operator's AGENTB_HOME folder, never tracked.
export async function operatorModel() {
  const home = process.env.AGENTB_HOME || join(process.env.USERPROFILE || "", ".agentb");
  const chosen = join(home, "review-connection.txt");
  const path = join(process.env.LOCALAPPDATA || "", "Agent_b", "harness.json");
  if (!existsSync(chosen) || !existsSync(path)) return null;
  const id = (await readFile(chosen, "utf8")).trim();
  const config = JSON.parse(await readFile(path, "utf8"));
  const connection = (config.connections || []).find((one) => one.id === id);
  if (!connection?.base_url) return null;
  const model = connection.models?.[0] || {};
  return { url: connection.base_url, model: model.model || connection.model, credential: connection.credential || "", nCtx: model.context?.n_ctx || 32768 };
}

async function freePort() {
  return new Promise((done, fail) => {
    const server = createServer();
    server.once("error", fail);
    server.listen(0, "127.0.0.1", () => { const { port } = server.address(); server.close(() => done(port)); });
  });
}

// One review in a profile of its own under the system temp folder, removed afterwards.
export async function runReview({ app, tag, files, model, allowance = allowanceSeconds, prompt }) {
  const root = await mkdtemp(join(tmpdir(), "Agent_b-self-review-"));
  const data = join(root, "data");
  let child;
  const started = Date.now();
  try {
    await mkdir(data, { recursive: true });
    const port = await freePort();
    const nCtx = model.nCtx || 32768;
    const config = {
      telemetry: { enabled: false }, config_version: 15, listen: `127.0.0.1:${port}`, workspace: join(root, "workspace"), log_dir: join(data, "logs"),
      connections: [{ id: "review", label: "review", base_url: model.url, model: model.model, credential: model.credential || "", request_timeout_s: 900, probe_mode: "off",
        context: { n_ctx: nCtx, reserve_output: Math.min(16384, Math.floor(nCtx / 4)) }, capabilities: { n_ctx: nCtx, streaming: true, tool_calls: true } }],
      agents: [{ name: "reviewer", b: "review", toolset: ["read_file", "list_dir", "search"] }],
      updates: { auto_check: false }, approval: { mode: "boundary-only" }, memory: { enabled: false },
      run: { max_turns: 60, cycle_window: 8, max_concurrent: 1, queue_depth: 0 },
    };
    await writeFile(join(data, "harness.json"), JSON.stringify(config));
    child = spawn(join(app, "Agent_b.exe"), ["-config", join(data, "harness.json"), "-app-root", app, "-data-root", data], { windowsHide: true, stdio: ["ignore", "pipe", "pipe"] });
    let output = "";
    child.stdout.on("data", (chunk) => { output = (output + chunk).slice(-4000); });
    child.stderr.on("data", (chunk) => { output = (output + chunk).slice(-4000); });
    if (process.env.SELF_REVIEW_DEBUG) child.once("exit", () => console.error(output));
    const base = `http://127.0.0.1:${port}`;
    let cookie = "", token = "";
    for (let attempt = 0; attempt < 900 && !token && child.exitCode === null; attempt++) {
      try {
        const response = await fetch(`${base}/chat`);
        const body = await response.text();
        cookie = (response.headers.getSetCookie?.()[0] || "").split(";", 1)[0];
        token = body.match(/agentb-mutation-token" content="([^"]+)"/)?.[1] || "";
      } catch { /* not listening yet */ }
      if (!token) await new Promise((done) => setTimeout(done, 100));
    }
    if (!token) { if (process.env.SELF_REVIEW_DEBUG) console.error(output); throw new Error("the released build did not start"); }
    const call = async (path, body) => {
      const response = await fetch(base + path, { method: body ? "POST" : "GET", headers: { Cookie: cookie, "X-AgentB-Mutation-Token": token, "Content-Type": "application/json" }, body: body && JSON.stringify(body) });
      return response.json();
    };
    const session = (await call("/api/sessions", { agent_id: "reviewer" })).session;
    const folder = (await call(`/api/state?session=${encodeURIComponent(session.id)}`)).sessions?.[session.id]?.workspace || session.workspace;
    if (!folder) throw new Error("the review chat has no folder");
    // the release's tree at its tag, read only by the reviewer
    const archive = spawnSync("git", ["archive", "--format=tar", tag], { cwd: repository, maxBuffer: 512 << 20, windowsHide: true });
    if (archive.status !== 0) throw new Error("the tag could not be read");
    await mkdir(folder, { recursive: true });
    const untar = spawnSync("tar", ["-x", "-f", "-", "-C", folder], { input: archive.stdout, windowsHide: true, maxBuffer: 64 << 20 });
    if (untar.status !== 0) throw new Error("the tree could not be written");
    await call("/api/message", { session_id: session.id, text: prompt || reviewPrompt(tag, files) });
    let stoppedEarly = "", status = "running";
    const deadline = started + allowance * 1000;
    for (;;) {
      const state = (await call(`/api/state?session=${encodeURIComponent(session.id)}`)).sessions?.[session.id];
      status = state?.run?.status || "";
      if (status && status !== "running" && status !== "queued" && status !== "starting" && status !== "stopping") break;
      if (Date.now() > deadline) {
        stoppedEarly = "past its allowance";
        await call("/api/stop", { session_id: session.id });
        await new Promise((done) => setTimeout(done, 3000));
        break;
      }
      await new Promise((done) => setTimeout(done, 1000));
    }
    const profiles = join(data, "profiles");
    const events = [];
    for (const profile of await readdir(profiles)) {
      const logs = join(profiles, profile, "logs");
      if (!existsSync(logs)) continue;
      for (const file of await readdir(logs)) {
        for (const line of (await readFile(join(logs, file), "utf8")).split(/\r?\n/)) {
          if (!line) continue;
          const event = JSON.parse(line);
          if (event.session_id === session.id || event.data?.session_id === session.id) events.push(event);
        }
      }
    }
    const history = await call(`/api/sessions/${encodeURIComponent(session.id)}/history`).catch(() => ({}));
    const answer = scrubPaths(lastAnswer(history, events), [folder, root, homedir()]);
    const contents = {};
    for (const file of files) contents[file] = await readFile(join(folder, file), "utf8").catch(() => "");
    return { events, answer, stoppedEarly, contents, seconds: Math.round((Date.now() - started) / 1000) };
  } finally {
    if (child && child.exitCode === null) {
      child.kill();
      await new Promise((done) => { child.once("exit", done); setTimeout(done, 5000); });
    }
    await rm(root, { recursive: true, force: true, maxRetries: 10, retryDelay: 300 }).catch(() => {});
  }
}

// No path under the review's folder or the operator's home goes into the record (item 369 check 5).
export function scrubPaths(text, roots) {
  let out = String(text || "");
  for (const root of roots.filter(Boolean)) {
    for (const form of new Set([root, root.replaceAll("\\", "/"), root.replaceAll("/", "\\")])) out = out.split(form).join(root === roots[0] ? "." : "~");
  }
  return out;
}

function lastAnswer(history, events) {
  const texts = [];
  const walk = (value) => {
    if (!value || typeof value !== "object") return;
    if (Array.isArray(value)) { value.forEach(walk); return; }
    if ((value.role === "assistant" || value.type === "agent" || value.type === "assistant") && typeof (value.text ?? value.content) === "string") texts.push(value.text ?? value.content);
    Object.values(value).forEach(walk);
  };
  walk(history);
  for (const event of events) if (event.type === "message.appended" && (event.data?.role === "assistant")) texts.push(String(event.data.text ?? event.data.content ?? ""));
  return texts.filter(Boolean).at(-1) || "";
}

async function reachable(model) {
  try {
    const response = await fetch(model.url.replace(/\/$/, "") + "/v1/models", { headers: model.credential ? { Authorization: `Bearer ${model.credential}` } : {}, signal: AbortSignal.timeout(10000) });
    return response.ok;
  } catch {
    return false;
  }
}

function argument(argv, name, fallback = "") {
  const index = argv.indexOf(`--${name}`);
  return index >= 0 ? argv[index + 1] : fallback;
}

// review: one release or one calibration run, written to its record. Always resolves with one line.
export async function review({ release, tag, files, notRead = [], model, app, out, allowance = allowanceSeconds }) {
  const sizes = {};
  for (const file of files) sizes[file] = Buffer.byteLength(git(["show", `${tag}:${file}`]));
  await mkdir(out, { recursive: true });
  const record = join(out, `${release}.md`);
  if (!model) {
    await writeFile(record, recordText({ release, files, notRead, sizes, error: "no model connection" }));
    return { line: "self-review: did not run: no model connection", record };
  }
  if (!(await reachable(model))) {
    await writeFile(record, recordText({ release, files, notRead, sizes, error: "the model did not answer" }));
    return { line: "self-review: did not run: the model did not answer", record };
  }
  let run;
  try {
    run = await runReview({ app, tag, files, model, allowance });
  } catch (error) {
    await writeFile(record, recordText({ release, files, notRead, sizes, error: String(error.message || error) }));
    return { line: `self-review: did not run: ${error.message || error}`, record };
  }
  const assessed = assessRun({ files, sizes, contents: run.contents, events: run.events, answer: run.answer, stoppedEarly: run.stoppedEarly });
  await writeFile(record, recordText({ release, files, notRead, sizes, assessed, seconds: run.seconds }));
  const line = assessed.complete ? `self-review: ${assessed.findings.length} findings in plan/review/${release}.md`
    : `self-review: incomplete, ${assessed.findings.length} findings in plan/review/${release}.md`;
  return { line, record, assessed, seconds: run.seconds };
}

export async function calibrate({ model, app, out, build, allowance = allowanceSeconds, label = "calibration" }) {
  const result = await review({ release: `${label}-${build}`, tag: calibration.tag, files: calibration.files, model, app, out, allowance });
  const assessed = result.assessed;
  const score = scoreCalibration(assessed?.findings || []);
  const row = {
    at: new Date().toISOString(), build, model: modelLabel, found: score.found, each: score.each, others: score.others.length,
    read_whole: !!assessed && calibration.files.every((file) => assessed.read[file] === "whole"),
    faults: Object.entries((assessed?.faults || []).reduce((all, fault) => ({ ...all, [fault.split(":")[0]]: (all[fault.split(":")[0]] || 0) + 1 }), {})).map(([name, count]) => `${name} ${count}`),
    seconds: result.seconds || 0, tokens: assessed?.tokens || 0, ran: !!assessed,
  };
  const ledger = join(out, "calibration.jsonl");
  const baseline = existsSync(ledger) ? (await readFile(ledger, "utf8")).split("\n").filter(Boolean).map((line) => JSON.parse(line)).filter((one) => one.baseline) : [];
  const compared = compareBaseline(row, baseline);
  if (label === "baseline") row.baseline = true;
  await appendFile(ledger, JSON.stringify(row) + "\n");
  return { row, compared, line: result.line, record: result.record };
}

async function main(argv) {
  const out = resolve(argument(argv, "out", join(repository, "plan", "review")));
  const url = argument(argv, "model-url");
  const model = url ? { url, model: argument(argv, "model-name", "stub"), credential: "", nCtx: Number(argument(argv, "n-ctx", "32768")) } : await operatorModel();
  const allowance = Number(argument(argv, "allowance-s", String(allowanceSeconds)));
  if (argv.includes("--calibrate")) {
    const app = resolve(argument(argv, "app"));
    const build = argument(argv, "build", app.split(/[\\/]/).at(-1));
    const runs = Number(argument(argv, "runs", "1"));
    for (let index = 0; index < runs; index++) {
      const { row, compared, line } = await calibrate({ model, app, out, build, allowance, label: argv.includes("--baseline") ? "baseline" : "calibration" });
      console.log(`${line}; calibration: ${row.found} of 5, ${row.others} others, read whole ${row.read_whole}${compared.compared ? `; ${compared.words}` : ""}`);
    }
    return;
  }
  const tag = argument(argv, "tag");
  const kind = argument(argv, "kind", "PATCH").toUpperCase();
  if (!shouldReview(kind)) {
    console.log(`self-review: not run for a ${kind} release`);
    return;
  }
  const since = argument(argv, "since") || previousMinor(tag, git(["tag", "--list", "v*"]).split("\n").filter(Boolean));
  const app = resolve(argument(argv, "app", join(repository, "candidates", tag)));
  const changed = changedSources(since, tag);
  const sizes = Object.fromEntries(changed.map((file) => [file.path, Buffer.byteLength(git(["show", `${tag}:${file.path}`]))]));
  const { given, left } = chooseFiles(changed, sizes, Math.floor((model?.nCtx || 32768) * 0.5));
  const { line } = await review({ release: tag, tag, files: given, notRead: left, model, app, out, allowance });
  console.log(line);
  if (existsSync(join(out, "calibration.jsonl"))) {
    const { compared } = await calibrate({ model, app, out, build: tag, allowance });
    console.log(compared.words);
  }
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  main(process.argv.slice(2)).catch((error) => console.log(`self-review: did not run: ${error.message || error}`)).finally(() => process.exit(0));
}
