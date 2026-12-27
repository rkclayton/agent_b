// Captures every chat state at the three window sizes with fictional data: the
// reference set the phone apps are matched against (item 3bt).
// usage: node tests/capture-parity.mjs DIRECTORY
import { mkdir, readFile, writeFile } from "node:fs/promises";
import { join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { chromium } from "@playwright/test";
import { auditLayoutSnapshot, collectLayoutSnapshot } from "./layout-gate.mjs";
import { bindTestProcesses, windowsTestBrowserArgs } from "../tools/test-process-job.mjs";

await bindTestProcesses();

const root = resolve(process.argv[2] || "captures/parity/pc/current");
const web = fileURLToPath(new URL("../web/", import.meta.url));
const indexHTML = await readFile(join(web, "index.html"), "utf8");
await mkdir(root, { recursive: true });

const connection = { id: "studio", label: "Studio PC", model: "atlas-large", ready: true, context: { n_ctx: 131072 } };
const thought = { type: "agent", key: "reason", run_id: "run", reasoning: "The two spring lists differ in one column.", reasoningTokens: 616, thinkingMS: 18000, done: true };
const tool = (key, name, args, ok = true, content = "done") => ({ type: "tool", key, callID: key, run_id: "run", name, args, content, result: { ok, ms: 420 } });
const notice = (type, data, key = type) => ({ type: "notice", key, run_id: "run", event: { type, data } });
const card = data => notice("approval.required", { call_id: "card", ...data }, "card");
const work = [thought, tool("t1", "read_file", { path: "garden/spring.csv" }, true, "bed,crop\nA,beans"), tool("t2", "shell", { command: "python compare.py spring.csv last-year.csv" }), tool("t3", "call_service", { service: "weather", method: "GET", path: "forecast" }, false, "timed out"), tool("t4", "write_file", { path: "garden/plan.md" })];
const answer = { type: "agent", key: "answer", run_id: "run", done: true, text: "Beans move to bed A this year.\n\n| Bed | Last year | This year |\n|---|---|---|\n| A | Carrots | Beans |\n| B | Beans | Squash |\n\n```python\nprint(\"bed A: beans\")\n```\n\nI saved the plan as `garden/plan.md`." };
const stopped = notice("run.stopped", { reason: "done", time: { total_ms: 184000 }, usage: { sent: 412000, cached: 380000, written: 8500 } });
const live = { activity: { stage: "call_model", stage_state: "enter", started_at: Date.now() - 18000, stream: { reasoning_chars: 2218, total_chars: 2218 } } };
const paused = { run: { status: "paused", run_id: "run" } };
const question = { kind: "question", name: "ask", question: "Which bed gets the beans?", choices: ["Bed A", "Bed B", "Both"] };
const states = {
  "new-chat": { chat: [] },
  "answer": { chat: [...work, answer, stopped] },
  "thinking": { chat: [{ ...thought, done: false }], ...live },
  "using-a-tool": { chat: [thought], activity: { started_at: Date.now() - 5000, active_tool: "read_file", tool_target: "garden/spring.csv" } },
  "compacting": { chat: [thought], activity: { started_at: Date.now() - 5000, stage: "compact", stage_state: "enter" } },
  "two-helpers": { chat: [thought], activity: { started_at: Date.now() - 5000, stage: "call_model", stage_state: "enter", helpers: [{ id: "a", status: "running", task: "Read the spring list" }, { id: "b", status: "running", task: "Read last year's list" }] } },
  "waiting-for-a-slot": { chat: [], run: { status: "queued", run_id: "run" }, activity: {} },
  "card-command": { chat: [thought], ...paused, card: { name: "shell", args: { command: "git push" }, standing_grant: { kind: "command", subject: "git push" } } },
  "card-folder": { chat: [thought], ...paused, card: { name: "read_file", boundary_escape: true, args: { outside_folder_card: true, outside_folders: ["C:\\work\\acme"], path: "C:\\work\\acme\\readme.txt" } } },
  "card-login": { chat: [thought], ...paused, card: { kind: "credential", name: "credential", args: { credential: "tickets", destination: "https://tickets.example.org" } } },
  "card-question": { chat: [thought], ...paused, card: question },
  "skip-chat": { chat: [...work, answer, stopped], permissions: "skip" },
  "contained-chat": { chat: [...work, answer, stopped], permissions: "contained" },
  "model-not-answering": { chat: [thought, notice("run.stopped", { reason: "model_unreachable", error: "no answer from Studio PC" })] },
  "run-failed": { chat: [thought, notice("run.stopped", { reason: "model_error", error: "The server sent an error." })] },
  // last: an opened row turns following off, which later states would inherit
  "answer-work-open": { chat: [...work, answer, stopped], open: true },
};
const sizes = [[304, 254], [1280, 860], [1920, 1080]];
const browser = await chromium.launch({ channel: "msedge", headless: true, args: windowsTestBrowserArgs });
const index = [], findings = [];

async function captureWidth([width, height]) {
  const context = await browser.newContext({ viewport: { width, height } });
  const session = { schema_version: 1, complete: true, id: "studio-1", label: "Spring beds", agent_id: "Gardener", role: "b", runnable: true, connection: "studio", connection_id: "studio", permissions: "ask", run: { status: "idle" }, activity: {}, chat: [], cursor: { generation: "parity", offset: 0 } };
  const state = { sessions: { "studio-1": session }, connections: [connection], config: { agents: [{ name: "Gardener", b: "studio" }], connections: [connection] }, profiles: { names: [] }, flow: { stages: [], edges: [] }, tools: [], plans: [], build: {} };
  await context.addInitScript(state => {
    sessionStorage.setItem("agentb.selection", JSON.stringify({ agent_id: "Gardener", session_id: "studio-1", surface: { kind: "chat", key: "studio-1" } }));
    globalThis.EventSource = class { constructor() { this.listeners = {}; globalThis.parityEvents = this; setTimeout(() => this.emit(state)); } addEventListener(type, fn) { (this.listeners[type] ||= []).push(fn); } emit(data) { for (const fn of this.listeners.snapshot || []) fn({ data: JSON.stringify({ type: "snapshot", data }) }); } close() {} };
  }, state);
  const page = await context.newPage();
  await page.route("**/*", route => { const path = new URL(route.request().url()).pathname; return path === "/chat" ? route.fulfill({ contentType: "text/html", body: indexHTML }) : path.startsWith("/api/") ? route.fulfill({ json: {} }) : route.fulfill({ path: web + path.replace(/^\/static\//, "") }); });
  await page.goto("http://parity.test/chat?setup=skip&session=studio-1");
  let previous = "";
  for (const [name, { chat, open, card: ask, ...overrides }] of Object.entries(states)) {
    const defaults = { permissions: "ask", run: { status: overrides.activity ? "running" : "idle", run_id: "run" }, activity: {}, pending_approval: null };
    Object.assign(session, defaults, overrides);
    session.chat = chat.length || name !== "new-chat" ? [{ type: "user", key: `request-${name}`, text: "Compare this spring's bed list with last year's and save a plan." }, ...chat] : [];
    if (ask) session.pending_approval = card(ask);
    session.cursor = { generation: `parity-${name}`, offset: (session.cursor.offset || 0) + 1 };
    await page.evaluate(next => globalThis.parityEvents.emit(next), state);
    await page.waitForTimeout(250);
    if (width === 304) await page.evaluate(() => { document.body.classList.add("chat-list-hidden"); document.body.classList.remove("chat-list-visible"); document.querySelector(".chat-list-panel").hidden = true; document.querySelector(".chat-list-handle").hidden = false; });
    if (open) await page.locator(".chat-work-summary-toggle").first().click();
    await page.waitForTimeout(100);
    const file = `chat-${name}-${width}.png`;
    await page.screenshot({ path: join(root, file), animations: "disabled" });
    index.push(`| [${file}](${file}) | Chat: ${name.replaceAll("-", " ")} | ${width} |`);
    const text = await page.locator("#chat-log").innerText();
    if (text === previous) findings.push(`${name} ${width}: shows the same text as the state before it`);
    previous = text;
    for (const finding of auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, "body"))) findings.push(`${name} ${width}: ${finding.rule} ${finding.element}: ${finding.detail}`);
  }
  await context.close();
}
try { await Promise.all(sizes.map(captureWidth)); }
finally { await browser.close(); }
index.sort();
await writeFile(join(root, "chat-index.md"), `| File | Screen | Width |\n|---|---|---|\n${index.join("\n")}\n`);
console.log(`${index.length} captures`);
for (const line of [...new Set(findings)]) console.log(line);
