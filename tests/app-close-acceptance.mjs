// Item 36r: closing the app while a run is in session asks first, and a run that ends with the app
// is recorded as that. The real app with the stand-in model, one app per test.
//   AGENTB_APP=<folder with Agent_b.exe> node --test tests/app-close-acceptance.mjs
// AGENTB_CLOSE_OUT=<folder> keeps the capture of the prompt there.
import assert from "node:assert/strict";
import { mkdir, mkdtemp, readdir, readFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { afterEach, test } from "node:test";
import { start, sleep } from "./ui-harness.mjs";

const app = resolve(process.env.AGENTB_APP || ".");
const out = process.env.AGENTB_CLOSE_OUT ? resolve(process.env.AGENTB_CLOSE_OUT) : "";
let harness, page;

const open = async (data, options = {}) => {
  harness = await start({ exe: join(app, "Agent_b.exe"), appRoot: resolve("."), data, viewport: { width: 1280, height: 860 }, ...options });
  page = await harness.context.newPage();
  await page.goto(`${harness.base}/chat`, { waitUntil: "domcontentloaded" });
  await page.locator("#chat-task").waitFor();
};
const fresh = async () => join(await mkdtemp(join(tmpdir(), "agentb-36r-")), "data");
afterEach(async () => { await harness?.stop(); harness = null; });

const send = async (text) => {
  await page.locator("#chat-task").fill(text);
  await page.locator("#chat-task").press("Enter");
};
const statuses = async () => Object.values((await harness.getState()).sessions).map((session) => session.run?.status || "idle");
const until = async (check, what, ms = 30000) => {
  for (const end = Date.now() + ms; Date.now() < end; await sleep(100)) if (await check()) return;
  throw new Error(`timed out: ${what}`);
};
// the same call the window's close button makes: the page's api with its token
const pageAPI = (path, body) => page.evaluate(async ([path, body]) => {
  const bus = await import(performance.getEntriesByType("resource").map((entry) => entry.name).find((name) => /\/js\/bus\.js/.test(name)));
  try { return { ok: true, value: await bus.api(path, body) }; } catch (error) { return { ok: false, status: error.status, message: error.message }; }
}, [path, body]);
const requestClose = () => pageAPI("/api/app-close", { action: "request" });
const prompt = () => page.locator(".confirm-popover.app-close-prompt");
const exited = () => harness.app.exitCode !== null || harness.app.signalCode !== null;
const waitExit = () => until(exited, "the app exited", 20000);
const stoppedRecords = async (dataRoot) => {
  const found = [];
  const walk = async (folder) => {
    for (const entry of await readdir(folder, { withFileTypes: true })) {
      const path = join(folder, entry.name);
      if (entry.isDirectory()) await walk(path);
      else if (entry.name.endsWith(".jsonl") && /[\\/]chats$/.test(folder)) for (const line of (await readFile(path, "utf8")).split("\n")) if (line.includes('"type":"run.stopped"')) found.push(JSON.parse(line));
    }
  };
  await walk(dataRoot);
  return found;
};

test("a close with a run working asks; Keep working and Escape leave it working; Close and end the run closes as app_closed 36r", async () => {
  const data = await fresh();
  await open(data);
  await send("follow fixture 400 250");
  await until(async () => (await statuses()).includes("running") && harness.modelRequests.length >= 2, "the run is working");
  let answer = await requestClose();
  assert.equal(answer.value?.closing, false, "the app did not close under the run");
  await prompt().waitFor();
  assert.match(await prompt().textContent(), /“[^”]+” has been working (under a minute|\d+ min)\. Closing ends the run\./);
  assert.equal(await page.evaluate(() => document.activeElement?.textContent), "Keep working", "Keep working is the default");
  if (out) { await mkdir(out, { recursive: true }); await page.screenshot({ path: join(out, "36r-close-prompt-1280x860.png") }); }
  await prompt().getByRole("button", { name: "Keep working" }).click();
  await prompt().waitFor({ state: "detached" });
  await sleep(500);
  assert.ok(!exited() && (await statuses()).includes("running"), "Keep working left the run working");
  answer = await requestClose();
  await prompt().waitFor();
  await page.keyboard.press("Escape");
  await prompt().waitFor({ state: "detached" });
  await sleep(500);
  assert.ok(!exited() && (await statuses()).includes("running"), "Escape left the run working");
  await requestClose();
  await prompt().getByRole("button", { name: "Close and end the run" }).click();
  await waitExit();
  const records = await stoppedRecords(data);
  assert.deepEqual(records.map((record) => record.data.reason), ["app_closed"]);
});

test("a run waiting on an approval is a run in session, and two runs are counted 36r", async () => {
  const data = await fresh();
  await open(data, { runtimeWindow: () => 32768, configure: (config) => { config.run.max_concurrent = 2; config.connections[0].capabilities.parallel_capacity = 2; } });
  const outside = join(data, "..", "outside", "report.txt");
  await mkdir(join(data, "..", "outside"), { recursive: true });
  await send(`outside fixture ${outside}`);
  await until(async () => (await statuses()).includes("paused"), "the run waits on its card");
  await requestClose();
  await prompt().waitFor();
  assert.match(await prompt().textContent(), /has been working .* Closing ends the run\./);
  await page.keyboard.press("Escape");
  await prompt().waitFor({ state: "detached" });
  // a second chat with a working run
  await pageAPI("/api/sessions", { label: "Second" });
  await until(async () => Object.keys((await harness.getState()).sessions).length >= 2, "the second chat exists");
  const second = Object.entries((await harness.getState()).sessions).find(([, session]) => session.label === "Second")[0];
  await page.goto(`${harness.base}/chat?session=${second}`, { waitUntil: "domcontentloaded" });
  await page.locator("#chat-task").waitFor();
  await send("follow fixture 400 250");
  await until(async () => (await statuses()).filter((status) => status === "running" || status === "paused").length >= 2, "two runs are in session");
  const answer = await requestClose();
  assert.equal(answer.value?.runs?.length, 2);
  await prompt().waitFor();
  assert.match(await prompt().textContent(), /^2 runs are working\. Closing ends them\./);
  await prompt().getByRole("button", { name: "Close and end the runs" }).click();
  await waitExit();
  assert.deepEqual((await stoppedRecords(data)).map((record) => record.data.reason).sort(), ["app_closed", "app_closed"]);
});

test("with no run in session the app closes with no prompt 36r", async () => {
  await open(await fresh());
  const answer = await requestClose();
  assert.equal(answer.value?.closing, true);
  await waitExit();
  assert.equal(await prompt().count().catch(() => 0), 0);
});

test("an update waits for the run: its row says so, and Update during a run asks 36r", async () => {
  await open(await fresh());
  await send("follow fixture 400 250");
  await until(async () => (await statuses()).includes("running"), "the run is working");
  const answer = await pageAPI("/api/update", { action: "install" });
  assert.equal(answer.ok, false);
  assert.equal(answer.status, 409);
  await prompt().waitFor();
  assert.match(await prompt().textContent(), /Updating restarts the app and ends the run\./);
  await prompt().getByRole("button", { name: "Keep working" }).click();
  assert.ok(!exited() && (await statuses()).includes("running"), "the run still works");
  // the row, with an update offered (as the update check would leave it)
  await page.evaluate(async () => {
    const bus = await import(performance.getEntriesByType("resource").map((entry) => entry.name).find((name) => /\/js\/bus\.js/.test(name)));
    bus.reduce({ type: "update.changed", data: { ...(bus.store.update || {}), available: true, version: "v9.9.9", error: "" } });
  });
  await page.locator(".chat-list-menu-button").click();
  await page.locator(".chat-list-main-menu").getByRole("button", { name: "Settings", exact: true }).click();
  await page.locator(".settings-nav button", { hasText: "About" }).click();
  await page.locator(".settings-content").getByText("v9.9.9 available · waits for the run to end").waitFor({ timeout: 15000 });
});

test("a process ended with a run open is recorded as app_ended by the next start, and the next run is told 36r", async () => {
  const data = await fresh();
  await open(data);
  await send("follow fixture 400 250");
  await until(async () => (await statuses()).includes("running") && harness.modelRequests.length >= 2, "the run is working");
  harness.app.kill(); // TerminateProcess: nothing in the process can write a record
  await waitExit();
  await harness.stop();
  assert.equal((await stoppedRecords(data)).length, 0, "the ended process wrote nothing");
  await open(data, { reuseConfig: true });
  const ended = (await stoppedRecords(data)).filter((record) => record.data.reason === "app_ended");
  assert.equal(ended.length, 1);
  assert.match(ended[0].data.detail, /its last record was at \d{4}-/);
  await send("hello again");
  await until(() => harness.modelRequests.length > 0, "the next run asked the model");
  const told = harness.modelRequests[0].messages.map((message) => typeof message.content === "string" ? message.content : JSON.stringify(message.content)).filter((text) => /prior run/i.test(text));
  assert.ok(told.some((text) => /the app ended while it worked/.test(text)), JSON.stringify(told));
  assert.ok(!told.some((text) => /stopped by you|you stopped it/.test(text)), JSON.stringify(told));
});
