// Item 38m (0): a stranger's first run on the API path. A fresh install is pointed, through the
// first-run screens, at an OpenAI-compatible server shaped like vLLM — a key required, no /props,
// /tokenize or /apply-template, its window published as max_model_len in the model list — and
// must reach a first answered chat with no help. Each step leaves a capture in --evidence.
//
// Usage: node tests/onboarding-api-acceptance.mjs --app <dir> --data <dir> --config <harness.json> --port <n> [--evidence <dir>]
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { createServer } from "node:http";
import { mkdir, readFile, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { chromium } from "playwright";
import { auditLayoutSnapshot, collectLayoutSnapshot } from "./layout-gate.mjs";

const args = Object.fromEntries(Array.from({ length: Math.floor(process.argv.slice(2).length / 2) }, (_, index) => [process.argv[index * 2 + 2].replace(/^--/, ""), process.argv[index * 2 + 3]]));
for (const key of ["app", "data", "config", "port"]) assert.ok(args[key], `missing --${key}`);
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
const KEY = "stand-in-key";
const MODEL = "stand-in/vllm-model";
const WINDOW = 131072;
const seen = new Map();
let probeRequests = 0, probing = 0, fixtureChats = 0, concurrentChats = 0;

const standIn = createServer(async (request, response) => {
  const path = request.url.split("?")[0];
  if (path === "/telemetry") { request.resume(); response.writeHead(202); return void response.end(); }
  seen.set(path, (seen.get(path) || 0) + 1);
  response.setHeader("Content-Type", "application/json");
  if (path === "/health") return void response.end();
  if (request.headers.authorization !== `Bearer ${KEY}`) { response.statusCode = 401; return void response.end(JSON.stringify({ error: "Unauthorized" })); }
  if (path === "/v1/models") return void response.end(JSON.stringify({ object: "list", data: [{ id: MODEL, object: "model", owned_by: "vllm", root: MODEL, max_model_len: WINDOW }] }));
  if (path !== "/v1/chat/completions") { response.statusCode = 404; return void response.end(JSON.stringify({ detail: "Not Found" })); }
  let raw = "";
  for await (const chunk of request) raw += chunk;
  const body = raw ? JSON.parse(raw) : {};
  if (body.model !== MODEL) { response.statusCode = 404; return void response.end(JSON.stringify({ error: { message: `The model \`${body.model}\` does not exist.` } })); }
  const tool = body.tool_choice === "required" && (body.tools || [])[0]?.function?.name;
  if (tool) return void response.end(JSON.stringify({ choices: [{ message: { content: "", tool_calls: [{ id: "stand-in-call", type: "function", function: { name: tool, arguments: tool === "read_file" ? "{\"path\":\"main.go\"}" : "{}" } }] }, finish_reason: "tool_calls" }], usage: { prompt_tokens: 10, completion_tokens: 3 } }));
  const user = body.messages?.findLast(message => message.role === "user")?.content || "";
  if (user === "Count from one to twenty in words.") {
    probeRequests++;
    const current = ++probing;
    await sleep(150);
    probing--;
    if (current > 3) response.statusCode = 503;
    return void response.end(JSON.stringify({ choices: [{ message: { content: "one two three" }, finish_reason: "stop" }], usage: { prompt_tokens: 10, completion_tokens: 3 } }));
  }
  if (typeof user === "string" && /^(parallel|serial) fixture [ab]$/.test(user)) {
    concurrentChats = Math.max(concurrentChats, ++fixtureChats);
    await sleep(user.startsWith("serial") ? 2500 : 800);
    fixtureChats--;
  }
  if (body.stream) {
    response.writeHead(200, { "Content-Type": "text/event-stream", "Cache-Control": "no-cache" });
    return void response.end(`data: ${JSON.stringify({ choices: [{ delta: { content: "stand-in vllm answer" }, finish_reason: "stop" }], usage: { prompt_tokens: 10, completion_tokens: 3 } })}\n\ndata: [DONE]\n\n`);
  }
  response.end(JSON.stringify({ choices: [{ message: { content: "stand-in vllm answer" }, finish_reason: "stop" }], usage: { prompt_tokens: 10, completion_tokens: 3 } }));
});
await new Promise((resolve) => standIn.listen(0, "127.0.0.1", resolve));
const standInURL = `http://127.0.0.1:${standIn.address().port}`;
const baseURL = `http://127.0.0.1:${args.port}`;

const initial = JSON.parse(await readFile(args.config, "utf8"));
assert.deepEqual(initial.connections, [], "a fresh install starts with no connection");
initial.telemetry = { ...initial.telemetry, endpoint: `${standInURL}/telemetry` };
await writeFile(args.config, `${JSON.stringify(initial)}\n`);

const app = spawn(join(args.app, "Agent_b.exe"), ["-config", args.config, "-app-root", args.app, "-data-root", args.data], { windowsHide: true, stdio: ["ignore", "pipe", "pipe"] });
app.stdout.on("data", (chunk) => process.stdout.write(chunk));
app.stderr.on("data", (chunk) => process.stderr.write(chunk));
const steps = [];
let browser, page;
// the two screens 38m changed pass the layout rules at the three window sizes
const audit = async (name) => {
  for (const [width, height] of [[304, 254], [1280, 860], [1920, 1080]]) {
    await page.setViewportSize({ width, height });
    const failures = auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, ".first-run"));
    assert.deepEqual(failures, [], `${name} at ${width}x${height}`);
    if (args.evidence) await page.screenshot({ path: join(args.evidence, `layout-${name}-${width}.png`) });
  }
  await page.setViewportSize({ width: 1250, height: 975 });
};
const capture = async (name, note) => {
  steps.push({ step: name, note });
  if (args.evidence) await page.screenshot({ path: join(args.evidence, `${String(steps.length).padStart(2, "0")}-${name}.png`) });
};
try {
  if (args.evidence) await mkdir(args.evidence, { recursive: true });
  for (let deadline = Date.now() + 20000; ; await sleep(100)) {
    try { if ((await fetch(`${baseURL}/chat`)).ok) break; } catch {}
    if (Date.now() > deadline) throw new Error("the fresh install never answered");
  }
  browser = await chromium.launch({ channel: "msedge", headless: true });
  page = await browser.newPage({ viewport: { width: 1250, height: 975 } });
  const pageErrors = [];
  page.on("pageerror", (error) => pageErrors.push(String(error.stack || error)));

  // the server is on this PC but is typed as another machine's address would be, so it
  // is taken for a remote one: no score, straight to the chat
  const remoteURL = `[::ffff:127.0.0.1]:${standIn.address().port}`;
  await page.goto(`${baseURL}/chat`);
  await page.getByRole("button", { name: "Help me start" }).click();
  await page.getByRole("button", { name: /Remote or API/ }).click();
  await page.getByLabel("Address").fill(remoteURL);
  await page.getByLabel("Address").press("Enter");
  const key = page.getByLabel("API key");
  await key.waitFor({ timeout: 60000 });
  await audit("key-asked");
  await capture("key-asked", "This server asks for a key.");
  await key.fill("wrong-key");
  await key.press("Enter");
  await page.locator(".first-run-problem").waitFor({ timeout: 60000 });
  const refusal = (await page.locator(".first-run-problem b").textContent()).trim();
  await audit("wrong-key");
  await capture("wrong-key", refusal);
  assert.equal(refusal, "The server refused that key.");
  assert.equal(await key.inputValue(), "wrong-key");
  await key.fill(KEY);
  await key.press("Enter");
  await page.getByText("connected · 1 model found").waitFor({ timeout: 60000 });
  await capture("found", "one model listed");
  await page.locator(".first-run-option").click();
  await page.waitForURL(/\/chat\?session=/);
  assert.equal(probeRequests, 0, "setup does not run the capacity measurement");
  await page.locator("#chat-task").fill("hello");
  await page.locator("#chat-send").click();
  await page.waitForFunction(() => document.querySelector("#chat-log")?.innerText.includes("stand-in vllm answer"), undefined, { timeout: 30000 });
  await capture("first-answer", "answered");

  const state = await (await page.request.get(`${baseURL}/api/state`)).json();
  const saved = state.config.connections?.[0];
  assert.equal(saved?.model, MODEL);
  assert.equal(saved?.context?.n_ctx, WINDOW);
  let measured;
  for (const deadline = Date.now() + 12000; Date.now() < deadline && !measured; await sleep(100)) {
    const measurement = (await (await page.request.get(`${baseURL}/api/state`)).json()).config.connections[0].measurement;
    if (measurement?.provenance === "first-reply-capacity") measured = measurement;
  }
  assert.equal(measured?.runs_at_once, 3);
  assert.equal(probeRequests, 10, "the probe visits 1, 2, 3, 4 once");
  // Settings' models table (2026-12-18) has no words for a measured number; the file holds it
  await capture("first-reply-capacity", `3 measured in ${measured.duration_ms} ms over 4 levels`);
  const parallel = await page.evaluate(async () => {
    const { api } = await import(new URL("bus.js", document.querySelector("script[src*='/js/build-check.js']").src).href);
    const second = await api("/api/sessions", { agent_id: "agent_b" });
    const firstID = new URL(location.href).searchParams.get("session");
    return await Promise.all([firstID, second.session.id].map((session_id, i) => api("/api/message", { session_id, text: `parallel fixture ${i === 0 ? "a" : "b"}` })));
  });
  assert.equal(parallel.length, 2);
  for (const deadline = Date.now() + 5000; Date.now() < deadline && concurrentChats < 2; await sleep(100)) {}
  assert.equal(concurrentChats, 2);
  for (const deadline = Date.now() + 5000; Date.now() < deadline && fixtureChats > 0; await sleep(100)) {}
  assert.equal(fixtureChats, 0);
  const [blocker, follower] = await page.evaluate(async (connectionID) => {
    const { api } = await import(new URL("bus.js", document.querySelector("script[src*='/js/build-check.js']").src).href);
    await api("/api/config", { connections: [{ id: connectionID, max_concurrent: 1 }] });
    const chat = async label => (await api("/api/sessions", { agent_id: "agent_b", label })).session.id;
    const first = await chat("Fixture blocking chat"), second = await chat("Fixture waiting chat");
    await api("/api/message", { session_id: first, text: "serial fixture a" });
    await api("/api/message", { session_id: second, text: "serial fixture b" });
    return [first, second];
  }, saved.id);
  await page.goto(`${baseURL}/chat?session=${follower}`);
  await page.getByText('waiting for chat: "Fixture blocking chat"', { exact: false }).first().waitFor();
  await capture("waiting-for-chat", `${follower} waited for ${blocker} using a typed limit of one`);
  assert.equal(probeRequests, 10);
  assert.deepEqual(pageErrors, []);
  process.stdout.write(`PASS: API path to a vLLM-shaped server answered a first chat (${[...seen].map(([path, count]) => `${path} ${count}`).join(", ")})\n`);
} catch (error) {
  if (page) await capture("failure", String(error.message || error).slice(0, 300)).catch(() => {});
  throw error;
} finally {
  if (args.evidence) await writeFile(join(args.evidence, "steps.json"), `${JSON.stringify(steps, null, 2)}\n`);
  await browser?.close().catch(() => {});
  if (app.exitCode === null) {
    if (process.platform === "win32") await new Promise((resolve) => spawn(`${process.env.SystemRoot}\\System32\\taskkill.exe`, ["/PID", String(app.pid), "/T", "/F"], { windowsHide: true, stdio: "ignore" }).once("exit", resolve));
    else app.kill("SIGTERM");
  }
  await new Promise((resolve) => standIn.close(resolve));
}
