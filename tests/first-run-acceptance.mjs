// Item 3cx: the first run, walked as a person walks it, on a fresh data folder with
// a stand-in model server. Every screen is measured at the three window sizes and
// captured in --evidence. This PC's hardware and the download are stood in for, so
// the pictures are the same on every machine; everything else is the real product.
//
// Usage: node tests/first-run-acceptance.mjs --exe <Agent_b.exe> --data <dir> [--app-root <dir>] [--evidence <dir>]
import assert from "node:assert/strict";
import { mkdir, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { auditLayoutSnapshot, collectLayoutSnapshot } from "./layout-gate.mjs";
import { sleep, start } from "./ui-harness.mjs";

const args = Object.fromEntries(Array.from({ length: Math.floor(process.argv.slice(2).length / 2) }, (_, i) => [process.argv[i * 2 + 2].replace(/^--/, ""), process.argv[i * 2 + 3]]));
for (const key of ["exe", "data"]) assert.ok(args[key], `missing --${key}`);
if (args.evidence) await mkdir(args.evidence, { recursive: true });
const KEY = "stand-in-key", GB = 2 ** 30;
let keyed = false, answers = true, sample = "";

const ui = await start({
  exe: args.exe, appRoot: args["app-root"] || ".", data: args.data, freshSetup: true, modelIDs: ["stand-in-model", "stand-in-model-small"],
  async modelHandler(request, response, body) {
    response.setHeader("Content-Type", "application/json");
    if (keyed && request.headers.authorization !== `Bearer ${KEY}`) { response.statusCode = 401; response.end(JSON.stringify({ error: { message: "Unauthorized" } })); return true; }
    if (!answers) { response.statusCode = 500; response.end(JSON.stringify({ error: { message: "stand-in fault" } })); return true; }
    const tool = (body.tools || []).find((item) => item.function?.name === "inspect_workspace");
    if (!tool && body.stream && /short report of these readings/.test(JSON.stringify(body.messages))) {
      response.setHeader("Content-Type", "text/event-stream");
      await sleep(700);
      for (let i = 0; i < 60; i++) { response.write(`data: ${JSON.stringify({ choices: [{ delta: { content: "word " }, finish_reason: null }] })}\n\n`); await sleep(25); }
      response.end(`data: ${JSON.stringify({ choices: [{ delta: {}, finish_reason: "stop" }], usage: { prompt_tokens: 1500, completion_tokens: 60 } })}\n\ndata: [DONE]\n\n`);
      return true;
    }
    if (!tool) return false;
    await sleep(60);
    response.end(JSON.stringify({ choices: [{ message: { content: "", tool_calls: [{ id: "stand-in-call", type: "function", function: { name: "inspect_workspace", arguments: JSON.stringify({ request: body.messages.at(-1).content }) } }] }, finish_reason: "tool_calls" }], usage: { prompt_tokens: 10, completion_tokens: 20 } }));
    return true;
  },
});
const problems = [], steps = [], timings = {};
let page;
const serverBase = `http://127.0.0.1:${ui.modelPort}`;
const heading = (name) => page.locator(".first-run h1", { hasText: name }).waitFor({ timeout: 30000 });
const shot = async (name) => {
  for (const [width, height] of [[304, 254], [1920, 1080], [1280, 860]]) {
    await page.setViewportSize({ width, height });
    const found = auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, ".first-run"));
    if (found.length) problems.push({ screen: name, width, found });
    if (args.evidence) await page.screenshot({ path: join(args.evidence, `${name}-${width}.png`) });
  }
};
const option = (name) => page.locator(".first-run-option", { hasText: name });
try {
  const hardware = {
    gpus: [{ vendor: "NVIDIA", name: "NVIDIA GeForce RTX 3080 Ti", vram_bytes: 12 * GB }], system_memory_bytes: 64 * GB, accelerators: { cuda: true },
    installed_models: [{ base_url: serverBase, name: "stand-in-model" }, { base_url: serverBase, name: "stand-in-model-small" }],
  };
  await ui.context.route("**/api/local-detection**", (route) => route.fulfill({ json: hardware }));
  page = await ui.context.newPage();
  const errors = [];
  page.on("pageerror", (error) => errors.push(String(error.stack || error)));
  page.on("request", (request) => { if (request.url().endsWith("/api/first-run/step")) steps.push(request.postDataJSON()); });

  // check 1: the window opens on the chat page with the question, and nothing else asked
  const opened = Date.now();
  await page.goto(`${ui.base}/chat`);
  await heading("Which model should I think with?");
  timings.first_screen_ms = Date.now() - opened;
  assert.match(page.url(), /\/chat/);
  await shot("1-ask");
  await page.getByRole("button", { name: "Settings", exact: true }).first().click();
  await page.locator("#settings-sheet, .settings-shell, [data-settings]").first().waitFor({ timeout: 15000 }).catch(() => {});
  sample = page.url();
  assert.match(sample, /#settings\//, "Settings opens from the first screen");
  await page.keyboard.press("Escape");
  await page.goto(`${ui.base}/chat`);

  const begun = Date.now();
  await page.getByRole("button", { name: "Help me start" }).click();
  await heading("How do you want to connect?");
  await page.locator("small", { hasText: "RTX 3080 Ti" }).waitFor();
  await shot("2-connect");

  // the remote way: nobody there, then a server that wants a key, a wrong key, the right one
  await option("Remote or API").click();
  await heading("Where is it?");
  const address = page.getByLabel("Address");
  await address.fill("127.0.0.1:9");
  await address.press("Enter");
  await page.locator(".first-run-problem").waitFor({ timeout: 60000 });
  await shot("4-nobody-there");
  assert.match(await page.locator(".first-run-problem").innerText(), /Nothing answered there\.[\s\S]*Try again/);
  await address.fill(`127.0.0.1:${ui.modelPort}`);
  await address.press("Enter");
  await page.getByText("connected · 2 models found").waitFor({ timeout: 60000 });
  await shot("4-found");
  // a server that answers its list and then fails the test message
  answers = false;
  await option("stand-in-model-small").click();
  await page.locator(".first-run-problem").waitFor({ timeout: 60000 });
  await shot("4-test-failed");
  answers = true;
  await page.getByRole("button", { name: "Close" }).click();
  await page.getByRole("button", { name: "Help me start" }).click();

  // the way through this PC
  await option("Use this PC").click();
  await heading("Use this PC");
  await shot("3-this-pc");
  await option("Tell me where it is").click();
  await heading("Where is it?");
  await shot("3-where");
  await page.getByRole("button", { name: "‹ back" }).click();
  let state = { running: false }, posted;
  await page.route("**/api/model-install", async (route) => {
    if (route.request().method() === "GET") return route.fulfill({ json: { state, catalog: { models: [
      { id: "small", label: "Stand-in 4B Q4_K_M", min_gib: 6, artifact: { bytes: 2.7 * GB } }, { id: "fits", label: "Stand-in 9B Q4_K_M", min_gib: 12, artifact: { bytes: 5.3 * GB } }] } } });
    if (route.request().method() === "POST") { posted = route.request().postDataJSON(); state = { running: true, phase: "download", text: "downloading", downloaded_bytes: 3.1 * GB, total_bytes: 5.3 * GB }; }
    return route.fulfill({ json: state });
  });
  await page.reload();
  await page.getByRole("button", { name: "Help me start" }).click();
  await option("Use this PC").click();
  await option("Install a model").click();
  await heading("This one fits your PC");
  await shot("3b-install");
  await option("recommended").click();
  await page.getByText("downloading 3.1 of 5.3 GB · then a quick test").waitFor();
  await shot("3b-downloading");
  assert.equal(posted.model_id, "fits");
  state = { running: false, phase: "failed", error: "Not enough disk space. The download needs 6 GB free." };
  await page.locator(".first-run-problem").waitFor();
  await shot("3b-disk-full");
  await page.getByRole("button", { name: "‹ back" }).click();
  await page.unroute("**/api/model-install");

  await option("I have a model already").click();
  await heading("Pick a model");
  await shot("3-pick");
  await option("stand-in-model").first().click();
  await page.locator(".first-run-wait").waitFor();
  await shot("5-testing");
  await page.getByRole("button", { name: "Start chatting" }).waitFor({ timeout: 90000 });
  await shot("5-score");
  timings.score_ms = Date.now() - begun;
  const shown = await page.locator(".first-run-body").innerText();
  assert.match(shown, /tok\/s[\s\S]*first answer[\s\S]*room to think[\s\S]*32k[\s\S]*tool use[\s\S]*10 \/ 10[\s\S]*memory left/, "the five measured bars are shown");
  await page.getByRole("button", { name: "Start chatting" }).click();
  await page.locator("#chat-task").waitFor({ state: "visible" });
  assert.equal(await page.locator("#first-run").isVisible(), false);
  await page.locator("#chat-task").fill("hello");
  await page.locator("#chat-send").click();
  await page.locator("#chat-log").getByText("ui harness reply").first().waitFor({ timeout: 30000 });
  const saved = (await ui.getState()).config;
  assert.equal(saved.connections.length, 1);
  assert.equal(saved.connections[0].model, "stand-in-model");
  const reopened = Date.now();
  await page.reload();
  await page.locator("#chat-task").waitFor({ state: "visible" });
  timings.reload_ms = Date.now() - reopened;
  assert.equal(await page.locator("#first-run").isVisible(), false, "once a model is set up the question is gone");
  // the same numbers in Settings, from the one test
  await page.evaluate(() => document.dispatchEvent(new CustomEvent("settings.open", { detail: { section: "connections" } })));
  await page.locator(".settings-score .score-row").first().waitFor({ timeout: 15000 });
  await sleep(1000);
  await page.locator(".settings-score").evaluate((node) => node.scrollIntoView({ block: "center" }));
  if (args.evidence) await page.screenshot({ path: join(args.evidence, "6-settings-1280.png") });
  assert.equal((await page.locator(".settings-score .score-number").innerText()).trim(), String(saved.connections[0].measurement.score.score));
  assert.deepEqual(errors, []);
  const names = steps.map((item) => item.step);
  for (const name of ["opened", "way_chosen", "detect", "address", "models_listed", "model_chosen", "test", "connected", "score_shown"]) assert.ok(names.includes(name), `the step ${name} was reported`);
  for (const item of steps) for (const value of Object.values(item)) assert.doesNotMatch(String(value), /127\.0\.0\.1|stand-in/, "no address or model name leaves in a step");
  if (args.evidence) await writeFile(join(args.evidence, "steps.json"), JSON.stringify({ steps, timings, shown, measurement: saved.connections[0].measurement, problems }, null, 2));
  assert.deepEqual(problems, [], "every screen passes the layout rules");
  process.stdout.write(`PASS: first run from the question to a first answer ${JSON.stringify(timings)}\n`);
} catch (error) {
  if (page) process.stderr.write(`detail ${await page.locator(".first-run-problem details").textContent({ timeout: 500 }).catch(() => "none")}\n`);
  if (args.evidence && page) await page.screenshot({ path: join(args.evidence, "failure.png") }).catch(() => {});
  if (problems.length) process.stderr.write(`${JSON.stringify(problems, null, 1).slice(0, 4000)}\n`);
  process.stderr.write(`steps ${JSON.stringify(steps)}\n`);
  throw error;
} finally {
  await ui.stop();
}
