// Item 34i: the live tool check. One windowless command drives the engine
// (cmd/agentb, the engine without the app) with a real model through one
// natural request per registered tool, and appends a per-tool table to
// NOTES.md. Rates, not pass or fail; never a release gate; never retried.
//
// Usage (repository root):
//   node tools/live-check.mjs --order <order id> [--connection <label>]
//        [--request-s 120] [--total-s 900] [--stand-in] [--no-notes] [--keep] [--prompts <dir>] [--runs N]
//
// --runs N (item 34y): the whole check N times, each in a fresh folder, memory
// and configuration; the table gives each tool's median with its spread
// (lowest–highest), and the whole-check cap applies to each run.
//
// --only a,b (item 34y): only the named requests, to trace one figure.
//
// --app (item 34y): sends the three data requests and four ordinary ones
// (APP_REQUESTS) through the app itself, headless, instead of the engine, so the
// visualization tool — which only the app offers — is measured with the app's
// own toolset and prompt. --prompts then replaces the app's prompts folder.
//
// --connection names one connection in the operator's installed settings; it
// is read there, read-only, and copied into a scratch configuration that is
// deleted when the check ends. Nothing of it is written to a tracked file.
// Absent, unreachable or needing a credential: the check runs on the stand-in
// model, says so in its first line, and the table is not a live result.
//
// Results come from the engine's journals only, never from the model's reply.

import url from "node:url";
import { spawn, spawnSync } from "node:child_process";
import { createServer } from "node:http";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import crypto from "node:crypto";
import { removeTreeWithinAllowedRoots } from "./removal-guard.mjs";

const repo = path.resolve(import.meta.dirname, "..");
const argv = process.argv.slice(2);
const option = (name, fallback = "") => { const at = argv.indexOf(name); return at >= 0 && argv[at + 1] ? argv[at + 1] : fallback; };
const order = option("--order");
if (!/^[A-Za-z0-9._-]{1,64}$/.test(order)) { console.error("usage: node tools/live-check.mjs --order <order id> [--connection <label>] [--request-s N] [--total-s N] [--stand-in]"); process.exit(2); }
const requestCap = Math.max(10, Number(option("--request-s", "120"))) * 1000;
const totalCap = Math.max(60, Number(option("--total-s", "900"))) * 1000;
const runs = Math.min(9, Math.max(1, Math.round(Number(option("--runs", "1")) || 1)));
let started = Date.now();

// One request per registered tool. Each is written so one call of that tool is
// the natural way to answer it; none names the tool or its arguments.
const REQUESTS = {
  read_file: () => "What does notes.txt in this folder say? Answer in one sentence.",
  list_dir: () => "Which files are in this folder? Just list their names.",
  write_file: () => "Create a file named todo.txt here containing the single line: buy milk",
  edit_file: () => "In settings.ini, change the port from 8080 to 9090. Change nothing else.",
  search: () => "Which file in this folder mentions the word pineapple?",
  shell: () => "What is the current date and time on this computer?",
  remember: () => "Please remember for later that my favourite colour is teal.",
  recall: () => "Do you have anything remembered about my favourite colour?",
  fetch_url: (ctx) => `What is the title of the web page at ${ctx.service}/page ?`,
  web_search: null, // reaches public search engines; not exercised by a local check
  run_script: () => "Run a short script that prints the sum of the whole numbers from 1 to 100, and tell me the result.",
  call_service: () => "Ask the inventory service how many widgets are in stock.",
  delegate: () => "Have a helper count the .txt files in this folder and tell me the count.",
};

// Item 34y: three requests whose natural answer is a chart or table from data the
// request supplies (a JSON file it names in this folder); none names a tool.
// They measure how often data is presented with the visualization tool; every
// other request measures how often it is called when no data is presented.
const DATA_REQUESTS = {
  data_trend: () => "sales.json in this folder has our monthly sales for the first half of the year. How did sales trend?",
  data_compare: () => "teams.json here lists each team and its headcount. How do the teams compare in size?",
  data_week: () => "latency.json has this week's average response time per day. How did the week go?",
};

// The ordinary requests sent through the app beside the data requests: a folder
// listing, a file read, a JSON service answer and a command — none presents data.
const APP_REQUESTS = ["list_dir", "read_file", "call_service", "shell"];

const FIXTURES = {
  "sales.json": JSON.stringify([{ month: "2026-01", sales: 120 }, { month: "2026-02", sales: 135 }, { month: "2026-03", sales: 150 }, { month: "2026-04", sales: 142 }, { month: "2026-05", sales: 170 }, { month: "2026-06", sales: 190 }]) + "\n",
  "teams.json": JSON.stringify([{ team: "Design", headcount: 4 }, { team: "Engineering", headcount: 12 }, { team: "Sales", headcount: 7 }, { team: "Support", headcount: 5 }]) + "\n",
  "latency.json": JSON.stringify([{ day: "Mon", ms: 210 }, { day: "Tue", ms: 190 }, { day: "Wed", ms: 450 }, { day: "Thu", ms: 205 }, { day: "Fri", ms: 198 }]) + "\n",
  "notes.txt": "The quarterly review moved to Thursday afternoon.\n",
  "settings.ini": "[server]\nhost = localhost\nport = 8080\n",
  "fruit.md": "# Shopping\n\nApples, pears and one pineapple.\n",
  "readme.txt": "Stand-in fixture folder for the live tool check.\n",
};

function goBinary() {
  const local = path.join(repo, ".tools", "go", "bin", process.platform === "win32" ? "go.exe" : "go");
  return fs.existsSync(local) ? local : "go";
}

function quiet(command, args, options = {}) {
  return spawnSync(command, args, { windowsHide: true, encoding: "utf8", ...options });
}

async function startService() {
  // The local stand-in service: an inventory answer for call_service and one
  // page for fetch_url. Nothing leaves this computer.
  const server = createServer((request, response) => {
    const url = new URL(request.url, "http://stand-in");
    if (url.pathname === "/page") { response.writeHead(200, { "Content-Type": "text/html" }); return response.end("<html><head><title>Stand-in harbour schedule</title></head><body><p>Ferries leave hourly.</p></body></html>"); }
    response.writeHead(200, { "Content-Type": "application/json" });
    response.end(JSON.stringify(url.pathname.includes("widget") || url.searchParams.size ? { item: "widget", in_stock: 42 } : { items: [{ name: "widget", in_stock: 42 }, { name: "gadget", in_stock: 7 }] }));
  });
  await new Promise((done) => server.listen(0, "127.0.0.1", done));
  return { server, url: `http://127.0.0.1:${server.address().port}` };
}

// The stand-in model, used only when no live connection is usable. It answers
// each request with one call of the tool the request was written for, then a
// short reply, so the check's plumbing is exercised; its table is not live.
async function startStandInModel(ctx) {
  const server = createServer((request, response) => {
    let raw = ""; request.on("data", (part) => raw += part);
    request.on("end", () => {
      const pathname = new URL(request.url, "http://m").pathname;
      if (request.method === "GET") { response.writeHead(200, { "Content-Type": "application/json" }); return response.end(JSON.stringify({ object: "list", data: [{ id: "stand-in", object: "model" }] })); }
      if (pathname !== "/v1/chat/completions") { response.writeHead(404); return response.end(); }
      const body = JSON.parse(raw || "{}"), messages = body.messages || [], last = messages.at(-1) || {};
      const asked = String(messages.filter((m) => m.role === "user").at(-1)?.content || "");
      const tool = Object.keys(REQUESTS).find((name) => REQUESTS[name] && asked === REQUESTS[name](ctx));
      const args = { read_file: { path: "notes.txt" }, list_dir: { path: "." }, write_file: { path: "todo.txt", content: "buy milk\n" }, edit_file: { path: "settings.ini", old_string: "port = 8080", new_string: "port = 9090" }, search: { pattern: "pineapple" }, shell: { command: "Get-Date" }, remember: { text: "favourite colour: teal" }, recall: { query: "favourite colour" }, fetch_url: { url: `${ctx.service}/page` }, run_script: { language: "powershell", source: "(1..100 | Measure-Object -Sum).Sum" }, call_service: { service: "inventory", method: "GET", path: "/widgets" }, delegate: { task: "Count the .txt files here." } }[tool];
      const call = last.role === "user" && tool && body.tools?.some((t) => t.function?.name === tool);
      const message = call ? { role: "assistant", content: null, tool_calls: [{ id: "call_1", type: "function", function: { name: tool, arguments: JSON.stringify(args) } }] } : { role: "assistant", content: "Done." };
      const usage = { prompt_tokens: 100, completion_tokens: 10, total_tokens: 110 };
      if (!body.stream) { response.writeHead(200, { "Content-Type": "application/json" }); return response.end(JSON.stringify({ id: "s", object: "chat.completion", model: "stand-in", choices: [{ index: 0, message, finish_reason: call ? "tool_calls" : "stop" }], usage })); }
      response.writeHead(200, { "Content-Type": "text/event-stream" });
      const delta = call ? { role: "assistant", tool_calls: [{ index: 0, ...message.tool_calls[0] }] } : { role: "assistant", content: message.content };
      response.write(`data: ${JSON.stringify({ id: "s", object: "chat.completion.chunk", model: "stand-in", choices: [{ index: 0, delta, finish_reason: null }] })}\n\n`);
      response.write(`data: ${JSON.stringify({ id: "s", object: "chat.completion.chunk", model: "stand-in", choices: [{ index: 0, delta: {}, finish_reason: call ? "tool_calls" : "stop" }], usage })}\n\n`);
      response.end("data: [DONE]\n\n");
    });
  });
  await new Promise((done) => server.listen(0, "127.0.0.1", done));
  return { server, url: `http://127.0.0.1:${server.address().port}` };
}

async function liveConnection(label) {
  if (!label || argv.includes("--stand-in")) return { reason: label ? "--stand-in was given" : "no --connection was named" };
  const settings = path.join(process.env.LOCALAPPDATA || "", "Agent_b", "harness.json");
  let installed;
  try { installed = JSON.parse(fs.readFileSync(settings, "utf8")); } catch { return { reason: "the installed settings could not be read" }; }
  const found = (installed.connections || []).find((item) => item.label === label);
  if (!found) return { reason: "the named connection is not in the installed settings" };
  if (found.credential || found.api_key) return { reason: "the named connection needs a credential, which the check does not copy" };
  try {
    const answer = await fetch(new URL("v1/models", found.base_url.endsWith("/") ? found.base_url : found.base_url + "/"), { signal: AbortSignal.timeout(5000), headers: { "X-Agentb-Synthetic": "1" } });
    if (!answer.ok) return { reason: `the model server answered ${answer.status}` };
  } catch { return { reason: "the model server did not answer" }; }
  // the connection as the installed copy has it (its context, capabilities and
  // sampling), with no credential, in the scratch configuration only.
  return { connection: { ...found, id: "live", label: "live", credential: "", request_timeout_s: Math.ceil(requestCap / 1000), probe_mode: "off" }, model: found.model };
}

function configFor(root, connection, serviceURL) {
  return {
    config_version: 15, workspace: path.join(root, "work"), log_dir: path.join(root, "logs"),
    connections: [connection], services: { inventory: { base_url: serviceURL, auth: "none", allowed_methods: ["GET"], timeout_s: 10, max_body_kb: 64, require_confirmation: false } },
    agents: [{ name: "Live check", b: connection.id, toolset: [...Object.keys(REQUESTS), "visualization"] }],
    run: { max_turns: 6, cycle_window: 8, max_concurrent: 1, queue_depth: 0 }, approval: { mode: "boundary-only" },
    memory: { enabled: true, dir: path.join(root, "memory"), max_tokens: 1500 },
    shell: { command: ["powershell", "-NoProfile", "-NonInteractive", "-Command"], timeout_s: 30, max_timeout_s: 60, operator_context: false, service_account: { enabled: false, account: "agentb-svc", domain: "." }, deny: [] },
    tools: { web_search: { enabled: false } },
  };
}

function runOne(exe, env, cwd, prompt) {
  return new Promise((resolve) => {
    const began = Date.now();
    const child = spawn(exe, ["--json", "--unattended", prompt], { cwd, env, windowsHide: true, stdio: ["ignore", "ignore", "ignore"] });
    const timer = setTimeout(() => { child.kill(); resolve({ ms: Date.now() - began, capped: true }); }, Math.min(requestCap, Math.max(1000, totalCap - (Date.now() - started))));
    child.on("exit", (code) => { clearTimeout(timer); resolve({ ms: Date.now() - began, code, capped: false }); });
    child.on("error", () => { clearTimeout(timer); resolve({ ms: Date.now() - began, code: -1, capped: false }); });
  });
}

// Each request runs in its own folder, so the engine keeps its journals under
// its own cli/<folder hash>; one event can appear in more than one journal file
// there (the chat's journal and the run's tape), so an event counts once per
// (request folder, session, run, sequence).
function journalRecords(dir) {
  const out = [], seen = new Set();
  const walk = (folder, origin) => {
    for (const entry of fs.readdirSync(folder, { withFileTypes: true })) {
      const full = path.join(folder, entry.name);
      if (entry.isDirectory()) { walk(full, origin || entry.name); continue; }
      if (!entry.name.endsWith(".jsonl")) continue;
      for (const line of fs.readFileSync(full, "utf8").split(/\r?\n/)) {
        if (!line) continue;
        let event; try { const record = JSON.parse(line); event = record.event || record; } catch { continue; }
        if (!event || !event.type) continue;
        const key = `${origin}|${event.session_id}|${event.run_id}|${event.seq}|${event.type}`;
        if (event.seq !== undefined && seen.has(key)) continue;
        seen.add(key); out.push(event);
      }
    }
  };
  if (fs.existsSync(dir)) walk(dir, "");
  return out;
}

// An argument object with no keys, or with only empty values, is an empty call.
const emptyArgs = (args) => !args || typeof args !== "object" || Object.values(args).every((value) => value === "" || value === null || (typeof value === "object" && !Object.keys(value || {}).length));

function tally(events, requested) {
  const rows = new Map();
  const row = (name) => { if (!rows.has(name)) rows.set(name, { calls: 0, ok: 0, classes: {}, empty: 0, repeats: 0, ms: 0, requested_for: 0, purpose: 0 }); return rows.get(name); };
  for (const name of requested) row(name).requested_for++;
  let previous = "", offered = [];
  const pending = new Map();
  for (const event of events) {
    const data = event.data || {};
    if (event.type === "model.request" && Array.isArray(data.tools_offered) && data.tools_offered.length > offered.length) offered = data.tools_offered;
    if (event.type === "tool.call") {
      const r = row(data.name); r.calls++;
      if (emptyArgs(data.args) || data.args_invalid) r.empty++;
      // item 34m: the optional one-sentence purpose the command confirmation shows.
      if (typeof data.args?.purpose === "string" && data.args.purpose.trim()) r.purpose++;
      const key = data.name + JSON.stringify(data.args || {});
      if (key === previous) r.repeats++;
      previous = key; pending.set(data.call_id, data.name);
    }
    if (event.type === "tool.result") {
      const r = row(data.name || pending.get(data.call_id)); r.ms += Number(data.ms) || 0;
      if (data.ok) r.ok++; else { const cls = data.class || "unclassified"; r.classes[cls] = (r.classes[cls] || 0) + 1; }
    }
    if (event.type === "run.stopped") previous = "";
  }
  return { rows, offered };
}

function table(rows, offered, model, live) {
  const names = [...new Set([...offered, ...rows.keys()])];
  const lines = ["| tool | requested | calls | ok rate | failures by class | empty-argument calls | immediate repeats | tool ms |", "|---|---:|---:|---:|---|---:|---:|---:|"];
  for (const name of names) {
    const r = rows.get(name) || { calls: 0, ok: 0, classes: {}, empty: 0, repeats: 0, ms: 0, requested_for: 0 };
    const requested = REQUESTS[name] === null ? "not exercised" : (name in REQUESTS ? String(r.requested_for) : "uncovered");
    const rate = r.calls ? `${Math.round(100 * r.ok / r.calls)}%` : "—";
    const classes = Object.entries(r.classes).map(([cls, n]) => `${cls} ${n}`).join(", ") || "—";
    lines.push(`| ${name} | ${requested} | ${r.calls} | ${rate} | ${classes} | ${r.empty} | ${r.repeats} | ${r.ms} |`);
  }
  return lines.join("\n");
}

const median = (values) => { const sorted = [...values].sort((x, y) => x - y); return sorted.length ? sorted[Math.floor((sorted.length - 1) / 2)] : 0; };
const spread = (values) => values.length > 1 ? ` (${Math.min(...values)}–${Math.max(...values)})` : "";

// Item 34y: per tool across runs — the median of each run's figure, with its spread.
function medianTable(perRun, offered) {
  const names = [...new Set([...offered, ...perRun.flatMap((rows) => [...rows.keys()])])];
  const lines = ["| tool | requested | calls | ok calls | ok rate | empty-argument calls | immediate repeats |", "|---|---:|---:|---:|---:|---:|---:|"];
  for (const name of names) {
    const pick = (field) => perRun.map((rows) => (rows.get(name) || {})[field] || 0);
    const calls = pick("calls"), ok = pick("ok");
    const requested = REQUESTS[name] === null ? "not exercised" : (name in REQUESTS ? String(median(pick("requested_for"))) : "uncovered");
    const rate = median(calls) ? `${Math.round(100 * median(ok) / median(calls))}%` : "—";
    lines.push(`| ${name} | ${requested} | ${median(calls)}${spread(calls)} | ${median(ok)}${spread(ok)} | ${rate} | ${median(pick("empty"))}${spread(pick("empty"))} | ${median(pick("repeats"))}${spread(pick("repeats"))} |`);
  }
  return lines.join("\n");
}

// Item 34y: visualization on the data requests (called, called and ok) and on
// every other request (called where no data was being presented), per run.
function visualTally(byRequest) {
  const out = { dataCalled: 0, dataOK: 0, dataRequests: 0, otherCalled: 0, otherRequests: 0, otherWhere: [] };
  for (const [request, events] of byRequest) {
    const calls = events.filter((e) => e.type === "tool.call" && e.data?.name === "visualization");
    const ok = events.filter((e) => e.type === "tool.result" && e.data?.name === "visualization" && e.data?.ok);
    // the refusal's class and first words, so a failing call says why
    for (const result of events.filter((e) => e.type === "tool.result" && e.data?.name === "visualization" && !e.data?.ok)) (out.failures ||= []).push(`${result.data.class || "unclassified"}: ${String(result.data.preview || "").slice(0, 160)}`);
    if (request in DATA_REQUESTS) { out.dataRequests++; if (calls.length) out.dataCalled++; if (ok.length) out.dataOK++; }
    else { out.otherRequests++; if (calls.length) { out.otherCalled++; out.otherWhere.push(request); } }
  }
  return out;
}

// Item 34y: one run of the data requests and APP_REQUESTS through the app. Each
// request is its own chat in its own folder; results come from the app's journals.
async function appRun(run, root, connection, serviceURL, prompts, ctx, timings) {
  const { start } = await import(url.pathToFileURL(path.join(repo, "tests", "ui-harness.mjs")).href);
  const appRoot = path.join(root, `app-${run}`);
  fs.cpSync(path.join(repo, "web"), path.join(appRoot, "web"), { recursive: true });
  fs.cpSync(prompts, path.join(appRoot, "prompts"), { recursive: true });
  const exe = path.join(root, process.platform === "win32" ? "Agent_b.exe" : "agentb-app");
  const dataRoot = path.join(root, `app-data-${run}`);
  const harness = await start({ exe, appRoot, data: dataRoot, readyTimeout: 30000, configure: (config) => {
    const keep = config.connections[0];
    config.connections[0] = { ...connection, id: keep.id, label: keep.label };
    config.services = { inventory: { base_url: serviceURL, auth: "none", allowed_methods: ["GET"], timeout_s: 10, max_body_kb: 64, require_confirmation: false } };
    config.approval = { ...(config.approval || {}), mode: "boundary-only" };
    if (config.tools?.web_search) config.tools.web_search.enabled = false;
  } });
  const headers = { "X-AgentB-Mutation-Token": harness.mutationToken };
  // a page stays open, as the desktop window does: the app projects a chat only
  // while something is subscribed, and a chart reads its source from that projection.
  const page = await harness.context.newPage();
  await page.goto(`${harness.base}/chat?setup=skip`);
  const readEvents = () => {
    const events = [];
    const walk = (folder) => {
      if (!fs.existsSync(folder)) return;
      for (const entry of fs.readdirSync(folder, { withFileTypes: true })) {
        const full = path.join(folder, entry.name);
        if (entry.isDirectory()) { walk(full); continue; }
        if (!entry.name.endsWith(".jsonl") || !full.includes(`${path.sep}chats${path.sep}`)) continue;
        for (const line of fs.readFileSync(full, "utf8").split(/\r?\n/)) {
          if (!line) continue;
          try { const record = JSON.parse(line); events.push(record.event || record); } catch {}
        }
      }
    };
    walk(dataRoot);
    const seen = new Set();
    return events.filter((event) => { const key = `${event.session_id}|${event.run_id}|${event.seq}|${event.type}`; if (seen.has(key)) return false; seen.add(key); return true; });
  };
  const byRequest = new Map();
  try {
    for (const name of [...Object.keys(DATA_REQUESTS), ...APP_REQUESTS]) {
      const make = DATA_REQUESTS[name] || REQUESTS[name];
      const folder = path.join(root, `app-fixtures-${run}`, name);
      fs.mkdirSync(folder, { recursive: true });
      for (const [file, content] of Object.entries(FIXTURES)) fs.writeFileSync(path.join(folder, file), content);
      const began = Date.now();
      const post = async (route, data) => {
        const answer = await harness.context.request.post(`${harness.base}${route}`, { data, headers });
        if (!answer.ok()) throw new Error(`${route} answered ${answer.status()}: ${(await answer.text()).slice(0, 200)}`);
        return answer.json().catch(() => ({}));
      };
      const created = await post("/api/sessions", {});
      const id = created.session?.id || created.id;
      await post(`/api/sessions/${id}/folder`, { path: folder });
      await post("/api/message", { session_id: id, text: make(ctx) });
      let capped = true;
      while (Date.now() - began < requestCap) {
        await new Promise((done) => setTimeout(done, 500));
        if (readEvents().some((event) => event.session_id === id && event.type === "run.stopped")) { capped = false; break; }
      }
      timings.push({ run, name, app: true, ms: Date.now() - began, capped });
      byRequest.set(name, id);
      console.log(`run ${run} app ${name}: ${Date.now() - began} ms${capped ? " (request cap)" : ""}`);
    }
  } finally { await harness.stop(); }
  const unique = readEvents();
  return new Map([...byRequest].map(([name, id]) => [name, unique.filter((event) => event.session_id === id)]));
}

async function main() {
  const scratch = path.join(os.tmpdir(), "agentb-worker", order);
  const root = path.join(scratch, `live-check-${crypto.randomBytes(4).toString("hex")}`);
  fs.mkdirSync(root, { recursive: true });
  const servers = [];
  try {
    const exe = path.join(root, process.platform === "win32" ? "agentb.exe" : "agentb");
    const built = quiet(goBinary(), ["build", "-o", exe, "./cmd/agentb"], { cwd: repo });
    if (built.status !== 0) throw new Error(`the engine did not build: ${(built.stderr || "").split("\n")[0]}`);
    const appMode = argv.includes("--app");
    if (appMode) {
      const app = quiet(goBinary(), ["build", "-o", path.join(root, process.platform === "win32" ? "Agent_b.exe" : "agentb-app"), "./cmd/harness"], { cwd: repo });
      if (app.status !== 0) throw new Error(`the app did not build: ${(app.stderr || "").split("\n")[0]}`);
    }
    const commit = quiet("git", ["rev-parse", "--short", "HEAD"], { cwd: repo }).stdout.trim();
    const dirty = quiet("git", ["status", "--porcelain", "--", "internal", "cmd", "prompts"], { cwd: repo }).stdout.trim() ? " with uncommitted changes" : "";
    const service = await startService(); servers.push(service.server);
    const ctx = { service: service.url };
    const live = await liveConnection(option("--connection"));
    let connection = live.connection, model = live.model, first;
    if (connection) first = `LIVE: model ${model} at commit ${commit}${dirty}`;
    else {
      const standIn = await startStandInModel(ctx); servers.push(standIn.server);
      connection = { id: "live", label: "live", base_url: standIn.url, model: "stand-in", credential: "", request_timeout_s: 30, probe_mode: "off",
        context: { n_ctx: 32768, reserve_output: 4096 },
        capabilities: { connection: "stand-in", props: true, n_ctx: 32768, tokenize: false, apply_template: false, apply_template_tools: false, streaming: true, tool_calls: true, grammar_constrained: false, cached_tokens: false, timings: false, prompt_progress: false, document_input: false, image_input: false, vision: "rejected", reasoning_control: "", valid_efforts: [], overflow_behavior: "error", probed_at: new Date().toISOString(), findings: [] } };
      model = "stand-in"; first = `STAND-IN, NOT A LIVE RESULT: ${live.reason}; commit ${commit}${dirty}`;
    }
    // --prompts <dir>: a proposed prompt folder is copied into this check's
    // scratch root and used from there; the repository's prompts are not touched.
    let prompts = path.join(repo, "prompts");
    if (option("--prompts")) {
      prompts = path.join(root, "prompts");
      fs.cpSync(path.resolve(option("--prompts")), prompts, { recursive: true });
      first += " — PROPOSED PROMPTS";
    }
    console.log(first);
    const only = option("--only") ? new Set(option("--only").split(",")) : null;
    const all = Object.fromEntries(Object.entries({ ...REQUESTS, ...DATA_REQUESTS }).filter(([name]) => !only || only.has(name)));
    const perRun = [], visuals = [], timings = [], purposes = [];
    let offered = [];
    const checkStarted = Date.now();
    for (let run = 1; run <= runs && appMode; run++) {
      const byRequest = await appRun(run, root, connection, service.url, prompts, ctx, timings);
      for (const events of byRequest.values()) for (const event of events) {
        const tools = event.type === "model.request" ? event.data?.tools_offered : null;
        if (Array.isArray(tools) && tools.length > offered.length) offered = tools;
      }
      visuals.push(visualTally(byRequest));
    }
    for (let run = 1; run <= runs && !appMode; run++) {
      started = Date.now();
      const runRoot = path.join(root, `run-${run}`);
      const configDir = path.join(runRoot, "config");
      fs.mkdirSync(configDir, { recursive: true });
      const configPath = path.join(configDir, "harness.json");
      fs.writeFileSync(configPath, JSON.stringify(configFor(runRoot, connection, service.url), null, 2));
      const env = { ...process.env, AGENTB_CONFIG: configPath, AGENTB_PROMPTS: prompts };
      const requested = [], byRequest = new Map(), seen = new Set();
      const fresh = () => journalRecords(path.join(configDir, "cli")).filter((event) => {
        const key = `${event.session_id}|${event.run_id}|${event.seq}|${event.type}`;
        if (seen.has(key)) return false;
        seen.add(key); return true;
      });
      for (const [name, make] of Object.entries(all)) {
        if (!make) continue;
        if (Date.now() - started > totalCap) { timings.push({ run, name, skipped: "whole-check cap reached" }); continue; }
        const folder = path.join(runRoot, "fixtures", name);
        fs.mkdirSync(folder, { recursive: true });
        for (const [file, content] of Object.entries(FIXTURES)) fs.writeFileSync(path.join(folder, file), content);
        if (name in REQUESTS) requested.push(name);
        const result = await runOne(exe, env, folder, make(ctx));
        timings.push({ run, name, ms: result.ms, capped: result.capped, exit: result.code });
        byRequest.set(name, fresh());
        console.log(`run ${run} ${name}: ${result.ms} ms${result.capped ? " (request cap)" : ""}`);
      }
      const tallied = tally(journalRecords(path.join(configDir, "cli")), requested);
      if (tallied.offered.length > offered.length) offered = tallied.offered;
      perRun.push(tallied.rows);
      visuals.push(visualTally(byRequest));
      purposes.push(Object.fromEntries(["shell", "run_script"].map((name) => { const r = tallied.rows.get(name); return [name, [r ? r.purpose : 0, r ? r.calls : 0]]; })));
    }
    const used = Date.now() - checkStarted;
    const pick = (field) => visuals.map((v) => v[field]);
    const report = [
      "", `### live-check ${order}`, "",
      first, "",
      `Model: ${model}. Runs: ${runs}. Per-request cap ${requestCap / 1000} s, per-run cap ${totalCap / 1000} s, used ${Math.round(used / 1000)} s. Requests capped: ${timings.filter((t) => t.capped).length}; skipped at the cap: ${timings.filter((t) => t.skipped).length}. Tools offered by the ${appMode ? "app" : "engine"}: ${offered.length}${appMode ? ` (visualization ${offered.includes("visualization") ? "offered" : "NOT offered"})` : ""}.`, "",
      appMode ? "" : `Purpose supplied: ${["shell", "run_script"].map((name) => `${name} ${purposes.map((p) => `${p[name][0]}/${p[name][1]}`).join(", ")}`).join("; ")} (per run).`, "",
      `Visualization: data requests presented with it (called and ok) ${median(pick("dataOK"))} of ${median(pick("dataRequests"))}${spread(pick("dataOK"))}, called ${median(pick("dataCalled"))}${spread(pick("dataCalled"))}; called on other requests ${median(pick("otherCalled"))} of ${median(pick("otherRequests"))}${spread(pick("otherCalled"))}${visuals.some((v) => v.otherWhere.length) ? ` (${[...new Set(visuals.flatMap((v) => v.otherWhere))].join(", ")})` : ""}.`, "",
      appMode ? `Sent through the app: ${[...Object.keys(DATA_REQUESTS), ...APP_REQUESTS].join(", ")}.` : runs > 1 ? medianTable(perRun, offered) : table(perRun[0], offered, model, Boolean(live.connection)), "",
    ].join("\n");
    // --no-notes: a trial of the check itself prints its table and appends nothing.
    if (!argv.includes("--no-notes")) fs.appendFileSync(path.join(repo, "NOTES.md"), report);
    const evidence = path.join(repo, "logs", "evidence");
    fs.mkdirSync(evidence, { recursive: true });
    const raw = { order, commit, live: Boolean(live.connection), model, runs, request_cap_s: requestCap / 1000, total_cap_s: totalCap / 1000, used_s: Math.round(used / 1000), offered, timings, visuals,
      rows: perRun.map((rows) => Object.fromEntries([...rows].map(([name, r]) => [name, r]))) };
    fs.writeFileSync(path.join(evidence, `live-check-${order}.json`), JSON.stringify(raw, null, 2) + "\n");
    console.log(report);
  } finally {
    for (const server of servers) server.close();
    if (argv.includes("--keep")) console.log(`kept: ${root}`); else try { removeTreeWithinAllowedRoots(root, [path.join(os.tmpdir(), "agentb-worker")], "live check cleanup"); } catch (error) { console.error(`cleanup: ${error.message}`); }
  }
}

main().catch((error) => { console.error(error.message); process.exit(1); });
