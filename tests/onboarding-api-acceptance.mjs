// Item 38m (0): a stranger's first run on the API path. A fresh install is pointed, through the
// setup wizard, at an OpenAI-compatible server shaped like vLLM — a key required, no /props,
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
import { bindTestProcesses, windowsTestBrowserArgs } from "../tools/test-process-job.mjs";

await bindTestProcesses();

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

const app = spawn(join(args.app, "Agent_b.exe"), ["-config", args.config, "-app-root", args.app, "-data-root", args.data], { windowsHide: true, stdio: ["ignore", "pipe", "pipe"], env: { ...process.env, AGENTB_FIXTURE_TELEMETRY: "1" } });
app.stdout.on("data", (chunk) => process.stdout.write(chunk));
app.stderr.on("data", (chunk) => process.stderr.write(chunk));
const steps = [];
let browser, page;
// the two screens 38m changed pass the layout rules at the three window sizes
const audit = async (name) => {
  for (const [width, height] of [[304, 254], [1280, 860], [1920, 1080]]) {
    await page.setViewportSize({ width, height });
    const failures = auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, ".setup-wizard"));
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
  browser = await chromium.launch({ channel: "msedge", headless: true, args: windowsTestBrowserArgs });
  page = await browser.newPage({ viewport: { width: 1250, height: 975 } });
  const pageErrors = [];
  page.on("pageerror", (error) => pageErrors.push(String(error.stack || error)));

  // The first screen, and Dan's first stop: it can be passed without a model.
  await page.goto(`${baseURL}/chat`);
  await page.waitForURL(/\/setup$/);
  await page.locator("h1").waitFor();
  // the local-install offer reads this PC's hardware first: say how long the button stays grey
  const install = page.locator('[data-action="install"]');
  const offered = Date.now();
  await page.waitForFunction(() => !document.querySelector('[data-action="install"]')?.disabled, undefined, { timeout: 30000 }).catch(() => {});
  const installNote = (await install.count()) ? `Install ${await install.isDisabled() ? "still disabled after 30 s" : `enabled after ${((Date.now() - offered) / 1000).toFixed(1)} s`}: ${(await page.locator(".setup-option .setup-fact").first().textContent()).trim() || "no model named"}` : "no install button";
  await capture("first-screen", installNote);
  await page.getByRole("button", { name: "Close setup" }).click();
  await page.waitForURL(/\/chat/);
  await sleep(500);
  await capture("closed-without-a-model", page.url().replace(baseURL, ""));

  // Her first try uses only what the first screen shows: an address typed without its scheme, no key.
  await page.goto(`${baseURL}/setup`);
  await page.getByLabel("Address").fill(standInURL.replace("http://", ""));
  await page.getByRole("button", { name: "Connect" }).click();
  await page.locator(".setup-check.bad").waitFor({ timeout: 60000 });
  const firstTry = (await page.locator(".setup-check.bad .setup-failure-line").textContent()).trim();
  assert.ok(await page.getByLabel("API key").isVisible(), "the check that needs the key shows its input");
  assert.ok(await page.getByRole("button", { name: "Continue", exact: true }).isVisible());
  await audit("key-asked");
  await capture("first-try-no-key", firstTry);
  await page.getByRole("button", { name: "Back" }).click();
  const keyShown = await page.getByLabel("API key").isVisible();
  await capture("back-after-refused-key", `API key field ${keyShown ? "shown" : "hidden behind More options"}`);
  await audit("key-field-after-back");
  assert.equal(firstTry, "The server asks for an API key.", "a host:port address reaches the server, which asks for its key");
  assert.ok(keyShown, "Back from a key refusal shows the key field");

  // Her path: the address as vLLM prints it, a wrong key first.
  await page.goto(`${baseURL}/setup`);
  await page.getByRole("button", { name: /More options/ }).click();
  await page.getByLabel("Address").fill(`${standInURL}/v1`);
  await page.getByLabel("API key").fill("wrong-key");
  await page.getByRole("button", { name: "Connect" }).click();
  await page.locator(".setup-check.bad").waitFor({ timeout: 60000 });
  const refusal = (await page.locator(".setup-check.bad .setup-failure-line").textContent()).trim();
  await capture("wrong-key", refusal);
  assert.equal(refusal, "The server refused the key.");

  assert.equal(await page.getByLabel("API key").inputValue(), "wrong-key");
  await page.getByLabel("API key").fill(KEY);
  await page.getByLabel("API key").press("Enter");
  await page.getByRole("button", { name: "Next" }).waitFor({ timeout: 60000 });
  await page.waitForFunction(() => !document.querySelector('[data-action="next"]')?.disabled, undefined, { timeout: 60000 });
  const checks = await page.locator(".setup-check").allInnerTexts();
  await capture("checked", checks.map((text) => text.replace(/\s+/g, " ").trim()).join(" | "));
  assert.equal(await page.locator('[data-field="context-pick"]').count(), 0, "the window the server publishes is used, not a guess to type");
  assert.ok(checks.some((text) => text.includes(WINDOW.toLocaleString("en-US"))), `context row shows ${WINDOW}`);

  await page.getByRole("button", { name: "Next" }).click();
  await page.getByRole("heading", { name: "agent_b is ready", exact: true }).waitFor();
  await capture("ready", (await page.locator(".setup-check").first().innerText()).replace(/\s+/g, " "));
  await page.getByRole("button", { name: "Finish" }).click();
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
  await page.evaluate(() => document.dispatchEvent(new CustomEvent("settings.open", { detail: { section: "connections" } })));
  await page.getByText("3 · measured", { exact: true }).waitFor();
  await capture("first-reply-capacity", `3 measured in ${measured.duration_ms} ms over 4 levels`);
  for (const [width, height] of [[304, 254], [1280, 860], [1920, 1080]]) {
    await page.setViewportSize({ width, height });
    await page.getByText("3 · measured", { exact: true }).scrollIntoViewIfNeeded();
    assert.deepEqual(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, ".server-card")), []);
    if (args.evidence) await page.screenshot({ path: join(args.evidence, `capacity-${width}.png`) });
  }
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
