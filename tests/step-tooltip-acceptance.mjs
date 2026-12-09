// Item 363 in the real app with the stand-in model: what a closed step's tooltip says, that no
// tooltip only repeats its row, that a step's time leaves out the wait for approval (live and
// after a reload), that decided lines and notices line up with the step rows' words, and that
// a tooltip holds still while the run updates its rows. Usage:
//   node tests/step-tooltip-acceptance.mjs --app <folder with Agent_b.exe> [--out captures/review]
import assert from "node:assert/strict";
import { mkdir, mkdtemp, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { start } from "./ui-harness.mjs";

const arg = (name, fallback) => { const at = process.argv.indexOf(name); return at > 0 ? process.argv[at + 1] : fallback; };
const app = resolve(arg("--app", "."));
const out = resolve(arg("--out", "captures/review"));
const sleep = (ms) => new Promise((done) => setTimeout(done, ms));
const sizes = [{ name: "1280x860", width: 1280, height: 860 }, { name: "304x254", width: 304, height: 254 }];

async function until(what, check, ms = 30000) {
  const deadline = Date.now() + ms;
  for (;;) {
    const value = await check();
    if (value) return value;
    if (Date.now() > deadline) throw new Error(`timed out waiting for ${what}`);
    await sleep(100);
  }
}

// every titled element in the chat: what it shows, what its tooltip says
function tooltipTable() {
  const rows = [];
  for (const node of document.querySelectorAll(".chat-page [title], #chat-page [title], main [title]")) {
    const title = node.getAttribute("title");
    if (!title || !node.getClientRects().length) continue;
    const shown = (node.innerText || node.textContent || "").replace(/\s+/g, " ").trim();
    const cut = node.scrollWidth > node.clientWidth + 1 || [...node.querySelectorAll("*")].some((child) => child.scrollWidth > child.clientWidth + 1);
    rows.push({ element: `${node.tagName.toLowerCase()}.${String(node.className || "").split(/\s+/).filter(Boolean).join(".")}`, shown: shown.slice(0, 80), title: title.slice(0, 160), repeats: title.replace(/\s+/g, " ").trim() === shown && !cut });
  }
  return rows;
}

// the left edge of each kind of row's first word
function wordEdges() {
  const textLeft = (node) => {
    const walker = document.createTreeWalker(node, NodeFilter.SHOW_TEXT);
    for (let text = walker.nextNode(); text; text = walker.nextNode()) {
      const at = text.textContent.search(/\S/);
      if (at < 0 || !text.parentElement.getClientRects().length) continue;
      const range = document.createRange(); range.setStart(text, at); range.setEnd(text, at + 1);
      return range.getBoundingClientRect().left;
    }
    return null;
  };
  const pseudoLeft = (node) => {
    // the visible words start after the unseen caret: measure the first character's box
    return textLeft(node);
  };
  return {
    phrases: [...document.querySelectorAll(".chat-work-rows .chat-work-row .chat-work-phrase")].filter((node) => node.getClientRects().length).map((node) => textLeft(node)),
    decided: [...document.querySelectorAll(".approval-decided")].filter((node) => node.getClientRects().length).map((node) => ({ text: node.textContent, left: pseudoLeft(node) })),
    notices: [...document.querySelectorAll(".chat-plain-notice")].filter((node) => node.getClientRects().length).map((node) => ({ text: node.textContent, left: pseudoLeft(node) })),
  };
}

const temp = await mkdtemp(join(tmpdir(), "agentb-363-"));
await mkdir(out, { recursive: true });
const harness = await start({ exe: join(app, "Agent_b.exe"), appRoot: resolve("."), data: join(temp, "data"), configure: (config) => { config.approval.mode = "all"; config.connections[0].request_timeout_s = 10; } });
const report = { item: "363", checks: {}, tooltips: {}, edges: {} };
const post = (path, data) => harness.context.request.post(`${harness.base}${path}`, { data, headers: { "X-AgentB-Mutation-Token": harness.mutationToken } });
try {
  const sessionID = Object.keys(harness.initial.sessions)[0];
  const page = await harness.context.newPage();
  await page.setViewportSize(sizes[0]);
  await page.goto(`${harness.base}/chat`, { waitUntil: "domcontentloaded" });
  await page.locator("#chat-composer").waitFor({ state: "attached" });
  assert.ok((await post("/api/message", { session_id: sessionID, text: "step tooltip fixture" })).ok());
  const pending = async () => (await harness.getState()).sessions[sessionID]?.pending_approval;
  const first = await until("the first card", pending);
  const fold = page.locator(".chat-work-summary-toggle").last();
  await fold.waitFor();
  if ((await fold.getAttribute("aria-expanded")) !== "true") await fold.click();
  // (c) the card waits five seconds; a waiting step shows no counting timer
  await sleep(1500);
  const waitingTimes = await page.locator(".chat-work-rows .tool-tick .chat-work-time").allTextContents();
  report.checks.waiting_step_time = waitingTimes;
  await sleep(3500);
  const waitingLater = await page.locator(".chat-work-rows .tool-tick .chat-work-time").allTextContents();
  report.checks.waiting_step_timer_still = JSON.stringify(waitingTimes) === JSON.stringify(waitingLater);
  await page.screenshot({ path: join(out, "363-waiting-on-card-1280x860.png") });
  assert.ok((await post("/api/approve", { session_id: sessionID, call_id: first.call_id || first.event?.data?.call_id || first.data?.call_id, decision: "once" })).ok());
  // (e) while the second call's arguments stream in, rest on the streaming row and watch the run
  const streaming = page.locator(".chat-streaming-tool").last();
  await streaming.waitFor({ timeout: 15000 });
  await streaming.hover();
  const watch = await page.evaluate(async () => {
    let titleChanges = 0, rowUpdates = 0;
    const titles = new MutationObserver((records) => { titleChanges += records.length; });
    for (const node of document.querySelectorAll(".chat-work-summary-toggle, .chat-work-rows [title], .chat-work-rows summary, .chat-work-rows button")) titles.observe(node, { attributes: true, attributeFilter: ["title"] });
    const row = [...document.querySelectorAll(".chat-streaming-tool")].at(-1);
    const updates = new MutationObserver((records) => { rowUpdates += records.length; });
    updates.observe(row, { childList: true, characterData: true, subtree: true });
    const before = row.textContent;
    await new Promise((done) => setTimeout(done, 5000));
    titles.disconnect(); updates.disconnect();
    return { titleChanges, seconds: 5, rowUpdatesPerSecond: rowUpdates / 5, rowBefore: before, rowAfter: row.textContent, headTitle: document.querySelector(".chat-work-summary-toggle")?.getAttribute("title") || "" };
  });
  report.checks.live_tooltip = watch;
  const second = await until("the second card", async () => { const card = await pending(); const id = card?.call_id || card?.event?.data?.call_id || card?.data?.call_id; return id && id !== (first.call_id || first.event?.data?.call_id || first.data?.call_id) ? card : null; });
  assert.ok((await post("/api/approve", { session_id: sessionID, call_id: second.call_id || second.event?.data?.call_id || second.data?.call_id, decision: "once" })).ok());
  await until("the run to finish", async () => (await harness.getState()).sessions[sessionID]?.run?.status === "idle", 30000);
  await sleep(500);
  const toggle = page.locator(".chat-work-summary-toggle").last();
  if ((await toggle.getAttribute("aria-expanded")) !== "true") await toggle.click();
  await sleep(300);
  const stepTimes = async () => page.evaluate(() => [...document.querySelectorAll(".chat-work-rows .tool-tick")].map((row) => ({ phrase: row.querySelector(".chat-work-phrase")?.textContent, time: row.querySelector(".chat-work-time")?.textContent, title: row.getAttribute("title") })));
  report.checks.steps_live = await stepTimes();
  for (const size of sizes) {
    await page.setViewportSize(size);
    if (size.width < 600) {
      // the chat list closed, as a person has it at the narrow size, and the steps in view
      await page.evaluate(() => localStorage.setItem("agentb.chat-list", JSON.stringify({ hidden: true })));
      await page.reload({ waitUntil: "domcontentloaded" });
      const narrow = page.locator(".chat-work-summary-toggle").last();
      await narrow.waitFor();
      if ((await narrow.getAttribute("aria-expanded")) !== "true") await narrow.click();
      await page.locator(".approval-decided").first().evaluate((node) => node.scrollIntoView({ block: "center" }));
    }
    await sleep(400);
    report.tooltips[size.name] = await page.evaluate(tooltipTable);
    report.edges[size.name] = await page.evaluate(wordEdges);
    await page.screenshot({ path: join(out, `363-finished-run-${size.name}.png`) });
  }
  await page.setViewportSize(sizes[0]);
  await page.reload({ waitUntil: "domcontentloaded" });
  await page.locator(".chat-work-summary-toggle").last().waitFor();
  const reopened = page.locator(".chat-work-summary-toggle").last();
  if ((await reopened.getAttribute("aria-expanded")) !== "true") await reopened.click();
  await sleep(500);
  report.checks.steps_after_reload = await stepTimes();
  // item 36q (a): a thought followed by a call rides on that call's row; opened, its text is first
  const carrier = page.locator(".chat-response-tool .tool-tick").first();
  await carrier.click();
  const thought = page.locator(".tool-thought").first();
  await thought.waitFor();
  report.checks.thought_title = await thought.textContent();
  report.checks.thought_first = await thought.evaluate((node) => node.nextElementSibling?.classList.contains("tool-detail"));
  await carrier.click();
  await carrier.hover();
  await page.screenshot({ path: join(out, "363-after-reload-1280x860.png") });
  // the table of the finished chat, and the word edges, are the evidence for (b) and (d)
  report.checks.repeats = Object.fromEntries(Object.entries(report.tooltips).map(([size, rows]) => [size, rows.filter((row) => row.repeats)]));
  report.checks.alignment = Object.fromEntries(Object.entries(report.edges).map(([size, edges]) => {
    const phrase = edges.phrases.filter((left) => left !== null);
    const reference = phrase.length ? Math.min(...phrase) : null;
    return [size, { reference, off: [...edges.decided, ...edges.notices].map((row) => ({ text: row.text, delta: reference === null || row.left === null ? null : +(row.left - reference).toFixed(2) })) }];
  }));
} catch (error) {
  const state = await harness.getState().catch(() => ({}));
  report.failure = { error: error.message, runs: Object.values(state.sessions || {}).map((session) => ({ run: session.run, last: (session.chat || []).slice(-3) })) };
  process.exitCode = 1;
} finally {
  await writeFile(join(out, "363-report.json"), JSON.stringify(report, null, 2));
  await harness.stop();
}
console.log(JSON.stringify(report.checks, null, 2));
if (!report.failure) {
  const { checks } = report;
  const [early, late] = checks.steps_live, ms = (text) => /ms$/.test(text) ? parseFloat(text) : parseFloat(text) * 1000;
  assert.ok(ms(early.time) < 1000, `a step that waited 5 s for approval reads ${early.time}`);
  assert.deepEqual(checks.steps_after_reload.map((row) => row.time), checks.steps_live.map((row) => row.time), "the same times after a reload");
  assert.ok(checks.waiting_step_timer_still && checks.waiting_step_time.every((time) => time === ""), `a step waiting for approval shows no timer: ${JSON.stringify(checks.waiting_step_time)}`);
  assert.equal(early.title, "Check the year before counting\nGet-Date -Format yyyy", "a command's tooltip is its purpose and its command");
  assert.ok(late.title.startsWith("Count the open alerts"));
  assert.equal(checks.thought_title, "First I check the year.\nThen I count the open alerts.\nThen I answer.");
  assert.equal(checks.thought_first, true, "opened, the thought's text is the first thing under its step");
  for (const [size, rows] of Object.entries(checks.repeats)) assert.deepEqual(rows, [], `no tooltip only repeats its row at ${size}`);
  for (const [size, { off }] of Object.entries(checks.alignment)) for (const row of off) assert.ok(row.delta !== null && Math.abs(row.delta) <= 1, `${row.text} sits ${row.delta} px from the step rows' words at ${size}`);
  assert.ok(checks.live_tooltip.rowUpdatesPerSecond >= 5, `the row updated ${checks.live_tooltip.rowUpdatesPerSecond} times a second`);
  assert.equal(checks.live_tooltip.titleChanges, 0, "no tooltip under the pointer changed while the row updated");
  console.log("step tooltip acceptance 363: pass");
}
