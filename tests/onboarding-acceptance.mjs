import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { createServer } from "node:http";
import { access, mkdir, readFile, readdir, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { chromium } from "playwright";
import { bindTestProcesses, windowsTestBrowserArgs } from "../tools/test-process-job.mjs";

await bindTestProcesses();

const args = Object.fromEntries(Array.from({ length: Math.floor(process.argv.slice(2).length / 2) }, (_, index) => {
  const offset = index * 2 + 2;
  return [process.argv[offset].replace(/^--/, ""), process.argv[offset + 1]];
}));
for (const key of ["app", "data", "config", "port"]) assert.ok(args[key], `missing --${key}`);

const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
let browserCookie = "";
const bootstrapHTTP = async (base, timeout = 15000) => {
  const deadline = Date.now() + timeout;
  while (Date.now() < deadline) {
    try {
      const response = await fetch(`${base}/chat`);
      const cookie = (response.headers.getSetCookie?.()[0] || response.headers.get("set-cookie") || "").split(";", 1)[0];
      if (response.ok && cookie) { browserCookie = cookie; return; }
    } catch {}
    await sleep(50);
  }
  throw new Error(`timed out bootstrapping ${base}`);
};
const waitJSON = async (url, timeout = 15000) => {
  const deadline = Date.now() + timeout;
  while (Date.now() < deadline) {
    try {
      const response = await fetch(url, { headers: browserCookie ? { Cookie: browserCookie } : {} });
      if (response.ok) return await response.json();
    } catch {}
    await sleep(50);
  }
  throw new Error(`timed out waiting for ${url}`);
};
const stopChild = async (child) => {
  if (!child) return;
  process.stdout.write(`Stopping disposable agent_b PID ${child.pid} (exitCode=${child.exitCode})\n`);
  if (child.exitCode !== null) return;
  if (process.platform === "win32") {
    const taskkill = spawn(`${process.env.SystemRoot}\\System32\\taskkill.exe`, ["/PID", String(child.pid), "/T", "/F"], {
      windowsHide: true,
      stdio: "ignore",
    });
    const taskkillExit = await new Promise((resolve) => taskkill.once("exit", resolve));
    if (taskkillExit !== 0) throw new Error(`taskkill failed for child process ${child.pid} with exit ${taskkillExit}`);
  } else {
    child.kill("SIGTERM");
  }
  for (let attempt = 0; attempt < 100 && child.exitCode === null; attempt += 1) await sleep(50);
  if (child.exitCode === null) throw new Error(`child process ${child.pid} did not stop`);
};

let requestCount = 0;
const fake = createServer(async (request, response) => {
  if (request.url === "/telemetry") {
    request.resume();
    response.writeHead(202);
    return void response.end();
  }
  requestCount += 1;
  response.setHeader("Content-Type", "application/json");
  if (request.url === "/props") return void response.end(JSON.stringify({ connection: "llama.cpp", n_ctx: 32768 }));
  if (request.url === "/v1/models") return void response.end(JSON.stringify({ data: [{ id: "onboarding-fake", context_length: 32768 }, { id: "onboarding-fake-second", context_length: 32768 }] }));
  let raw = "";
  for await (const chunk of request) raw += chunk;
  const body = raw ? JSON.parse(raw) : {};
  if (request.url === "/tokenize") return void response.end(JSON.stringify({ tokens: [1, 2, 3] }));
  if (request.url === "/apply-template") return void response.end(JSON.stringify({ prompt: JSON.stringify({ messages: body.messages || [], tools: body.tools || [] }) }));
  if (request.url !== "/v1/chat/completions") {
    response.statusCode = 404;
    return void response.end(JSON.stringify({ error: "not found" }));
  }
  if (body.top_p <= 0) {
    response.statusCode = 400;
    return void response.end(JSON.stringify({error:{message:"top_p must be greater than zero"}}));
  }
  if (JSON.stringify(body.messages || []).length > 100000) {
    response.statusCode = 400;
    return void response.end(JSON.stringify({ error: "context length exceeds token limit" }));
  }
  if (body.tool_choice === "required" && (body.tools || []).some((tool) => tool?.function?.name === "read_file")) {
    return void response.end(JSON.stringify({ choices: [{ message: { content: "", tool_calls: [{ id: "onboarding-probe-read", type: "function", function: { name: "read_file", arguments: "{\"path\":\"main.go\"}" } }] }, finish_reason: "tool_calls" }], usage: { prompt_tokens: 10, completion_tokens: 3 } }));
  }
  if (body.tool_choice === "required" && (body.tools || []).some((tool) => tool?.function?.name === "inspect_workspace")) {
    await sleep(2000);
    const brief = body.messages?.at(-1)?.content || "";
    return void response.end(JSON.stringify({ choices: [{ message: { content: "", tool_calls: [{ id: "onboarding-measure", type: "function", function: { name: "inspect_workspace", arguments: JSON.stringify({ request: brief }) } }] }, finish_reason: "tool_calls" }], usage: { prompt_tokens: 10, completion_tokens: 3 } }));
  }
  if (body.stream) {
    response.writeHead(200, { "Content-Type": "text/event-stream", "Cache-Control": "no-cache" });
    return void response.end(`data: ${JSON.stringify({ choices: [{ delta: { content: "onboarding fake response" }, finish_reason: "stop" }], usage: { prompt_tokens: 10, completion_tokens: 3 } })}\n\ndata: [DONE]\n\n`);
  }
  response.end(JSON.stringify({ choices: [{ message: { content: "onboarding fake response" }, finish_reason: "stop" }], usage: { prompt_tokens: 10, completion_tokens: 3 } }));
});
await new Promise((resolve) => fake.listen(0, "127.0.0.1", resolve));
const fakePort = fake.address().port;
const baseURL = `http://127.0.0.1:${args.port}`;

const initial = JSON.parse(await readFile(args.config, "utf8"));
// Keep the opt-in default under test while keeping fixture events local.
initial.telemetry = { ...initial.telemetry, endpoint: `http://127.0.0.1:${fakePort}/telemetry` };
await writeFile(args.config, `${JSON.stringify(initial)}\n`);
assert.deepEqual(initial.connections, [], "fresh disposable install must start with connections:[]");
assert.deepEqual(initial.agents, [], "fresh disposable install must start with agents:[]");
const profileData = initial.profiles?.active ? join(args.data, "profiles", initial.profiles.active) : args.data;

const app = spawn(join(args.app, "Agent_b.exe"), ["-config", args.config, "-app-root", args.app, "-data-root", args.data], {
  env: { ...process.env, AGENTB_FIXTURE_TELEMETRY: "1" },
  windowsHide: true,
  stdio: ["ignore", "pipe", "pipe"],
});
app.stdout.on("data", (chunk) => process.stdout.write(chunk));
app.stderr.on("data", (chunk) => process.stderr.write(chunk));
let browser;
try {
  await bootstrapHTTP(baseURL);
  await waitJSON(`${baseURL}/api/state`);
  await assert.rejects(access(join(profileData, "logs", "retention-expired-working.jsonl")), "expired working JSONL must be pruned on startup");
  await access(join(profileData, "logs", "evidence", "retention-expired-evidence.jsonl"));
  await access(join(profileData, "chats", "retention-retained-chat.jsonl"));
  const startupEvents = (await readdir(join(profileData, "logs"))).filter((name) => name.endsWith(".jsonl"));
  const retentionEvents = [];
  for (const name of startupEvents) {
    for (const line of (await readFile(join(profileData, "logs", name), "utf8")).split(/\r?\n/).filter(Boolean)) {
      const event = JSON.parse(line);
      if (event.type === "log.retention") retentionEvents.push(event);
    }
  }
  assert.ok(retentionEvents.some((event) => event.data?.days === 1 && event.data?.files?.includes("retention-expired-working.jsonl")), "startup tape must record the expired working log");
  browser = await chromium.launch({ channel: "msedge", headless: true, args: windowsTestBrowserArgs });
  const page = await browser.newPage({ viewport: { width: 1250, height: 975 } });
  const pageErrors = [];
  page.on("response", async (response) => {
    if (response.url().endsWith("/probe") || (!response.ok() && response.url().includes("/api/"))) process.stdout.write(`Setup check: ${response.status()} ${await response.text()}\n`);
  });
  page.on("pageerror", (error) => pageErrors.push(String(error.stack || error)));
  // item 3cx (710): the first run is an empty chat that offers help, not a jump to Setup
  await page.goto(`${baseURL}/chat`);
  await page.getByRole("link", { name: "Help me start" }).or(page.getByRole("button", { name: "Help me start" })).click();
  await page.waitForURL(/\/setup$/);
  if (args.evidence) {
    await mkdir(args.evidence, { recursive: true });
    await page.screenshot({ path: join(args.evidence, "setup-1-where-is-your-model.png") });
  }
  await page.getByRole("button", { name: /Remote or API/ }).click();
  await page.locator('[data-field="address"]').fill(`http://127.0.0.1:${fakePort}`);
  await page.getByRole("button", { name: "Connect" }).click();
  await page.locator('[data-field="model-pick"]').selectOption("onboarding-fake", { timeout: 60000 });
  await page.locator('[data-action="next"]:enabled').waitFor({ timeout: 60000 });
  if (args.evidence) await page.screenshot({ path: join(args.evidence, "setup-2-checking.png") });
  await page.getByRole("button", { name: "Next" }).click();
  await page.getByRole("heading", { name: "agent_b is ready", exact: true }).waitFor();
  assert.equal(await page.locator("h1").textContent(), "agent_b is ready");
  assert.equal(await page.getByRole("switch").getAttribute("aria-checked"), "true");
  if (args.evidence) await page.screenshot({ path: join(args.evidence, "setup-3-ready.png") });
  await page.getByRole("button", { name: "Start chatting" }).click();
  await page.waitForURL(/\/chat\?session=main$/);
  await page.locator("#chat-task").fill("acceptance: first-run API-only chat");
  await page.locator("#chat-send").click();
  await page.waitForFunction(() => document.querySelector("#chat-log")?.innerText.includes("onboarding fake response"), undefined, { timeout: 15000 });
  let state = await waitJSON(`${baseURL}/api/state`);
  // agents bind their model through model_assignment since 7963a179; b is the legacy field (item 34m).
  assert.equal(state.config.agents?.[0]?.model_assignment?.connection_id ?? state.config.agents?.[0]?.b, "setup-model");
  assert.equal(state.config.agents?.[0]?.c || "", "");
  assert.equal(state.config.agents?.[0]?.d || "", "");
  assert.equal(state.config.connections?.[0]?.context?.n_ctx, 32768);

  await page.goto(`${baseURL}/setup?from=settings`);
  await page.getByRole("button", { name: /More options/ }).click();
  await page.getByLabel("Address").fill(`http://127.0.0.1:${fakePort}`);
  await page.getByLabel("Model").fill("onboarding-fake-second");
  await page.getByRole("button", { name: "Connect" }).click();
  await page.getByRole("button", { name: "Next" }).waitFor({ timeout: 60000 });
  await page.getByRole("button", { name: "Next" }).click();
  assert.equal(await page.getByRole("switch").count(), 0, "Settings setup must not show the diagnostics switch");
  // Adding a model from Settings ends with Save and returns to Settings > Models (item 34m).
  await page.getByRole("button", { name: "Save", exact: true }).click();
  await page.waitForURL(/\/chat\?setup=skip#settings\/models$/);
  state = await waitJSON(`${baseURL}/api/state`);
  assert.equal(state.config.connections?.length, 2);
  // agents bind their model through model_assignment since 7963a179; b is the legacy field (item 34m).
  assert.equal(state.config.agents?.[0]?.model_assignment?.connection_id ?? state.config.agents?.[0]?.b, "setup-model");
  // The agent's second and third slots were removed with in-product planning (rel-1.62.269);
  // the second tested connection is kept as its own connection.
  assert.equal(state.config.connections?.[1]?.id, "setup-model-2");
  assert.equal(state.config.agents?.[0]?.c, undefined);
  assert.equal(state.config.agents?.[0]?.d || "", "");
  assert.equal(Object.keys(state.sessions || {}).length, 1);
  assert.deepEqual(pageErrors, []);
  process.stdout.write(`PASS: three-screen Setup saved the server window, kept both tested connections with the first as b, and reached a working chat (${requestCount} fake requests)\n`);
} catch (error) {
  if (args.evidence && browser) {
    for (const page of browser.contexts().flatMap((context) => context.pages())) {
      await page.locator("details").evaluateAll((nodes) => nodes.forEach((node) => { node.open = true; }));
      await page.screenshot({ path: join(args.evidence, "setup-failure.png") });
      await writeFile(join(args.evidence, "setup-failure.txt"), await page.locator("body").innerText());
    }
  }
  throw error;
} finally {
  await browser?.close().catch(() => {});
  await stopChild(app);
  await new Promise((resolve) => fake.close(resolve));
}
