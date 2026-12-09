// Item 36q: an opened step list is short. The real app with the stand-in model.
//   AGENTB_APP=<folder with Agent_b.exe> node --test tests/step-list-acceptance.mjs
// AGENTB_STEP_OUT=<folder> keeps the captures there; AGENTB_WEB_ROOT=<folder> serves another copy
// of the pages (W0 drew the capture's shape with the released ones).
import assert from "node:assert/strict";
import { mkdir, mkdtemp } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { after, before, test } from "node:test";
import { start } from "./ui-harness.mjs";

const app = resolve(process.env.AGENTB_APP || ".");
const webRoot = resolve(process.env.AGENTB_WEB_ROOT || ".");
const out = process.env.AGENTB_STEP_OUT ? resolve(process.env.AGENTB_STEP_OUT) : "";
let harness, page, data;

const open = async (reuseConfig = false) => {
  harness = await start({ exe: join(app, "Agent_b.exe"), appRoot: webRoot, data, reuseConfig, contextSize: 262144, reportedContext: 262144, viewport: { width: 1280, height: 860 } });
  page = await harness.context.newPage();
  await page.goto(`${harness.base}/chat`, { waitUntil: "domcontentloaded" });
  await page.locator("#chat-task").waitFor();
};
before(async () => {
  data = join(await mkdtemp(join(tmpdir(), "agentb-36q-")), "data");
  if (out) await mkdir(out, { recursive: true });
  await open();
});
after(async () => { await harness?.stop(); });

// a turn's fold is the last one only once it exists: wait for the new one before using it
const send = async (text) => {
  const folds = await page.locator("#chat-log .chat-work-fold").count();
  await page.locator("#chat-task").fill(text);
  await page.locator("#chat-task").press("Enter");
  await page.waitForFunction((count) => document.querySelectorAll("#chat-log .chat-work-fold").length > count, folds, { timeout: 30000 });
};
const turn = () => page.locator("#chat-log .chat-work-fold").last();
const openTurn = async () => {
  const toggle = turn().locator(".chat-work-summary-toggle");
  if (await toggle.getAttribute("aria-expanded") !== "true") await toggle.click();
};
// finished: the newest turn's head says what it did and its answer is the chat's last line
// (older answers can leave the page's history window, so they are not counted)
const done = async () => {
  await page.waitForFunction(() => {
    const folds = document.querySelectorAll("#chat-log .chat-work-fold"), last = folds[folds.length - 1];
    return /^Worked/.test(last?.querySelector(".chat-work-summary")?.textContent || "") && /step list done/.test(last.closest(".chat-entry")?.textContent || "");
  }, null, { timeout: 240000 });
};
// a row is a direct child of the opened list that is not a file change drawn under its step
const rows = () => turn().locator(".chat-work-rows > :not(.chat-file-changes, .file-changes, [class*='file-change'])");
const rowTexts = async () => (await rows().evaluateAll((nodes) => nodes.map((node) => (node.querySelector(":scope > .chat-work-row, :scope > summary, :scope .chat-work-row") || node).textContent.replace(/\s+/g, " ").trim())));
const capture = async (name) => { if (out) await page.screenshot({ path: join(out, `36q-${name}-1280x860.png`) }); };

test("the capture's shape draws 11 rows, each step with its own time and its thought's 36q", async () => {
  await send("step list fixture capture");
  await done();
  await openTurn();
  const texts = await rowTexts();
  await capture("capture-shape");
  assert.equal(texts.length, 11, texts.join("\n"));
  assert.equal(texts.filter((text) => /^Ran Start-Sleep/.test(text)).length, 4, texts.join("\n"));
  assert.equal(texts.filter((text) => /Edited steps\.txt 2 times/.test(text)).length, 3, texts.join("\n"));
  assert.ok(texts.filter((text) => !/thought/.test(text)).length <= 1, "every step row but the last thought carries a thought time");
  assert.ok(!texts.some((text) => /^Thought/.test(text) && texts.indexOf(text) < texts.length - 1), "no thought row before a step");
});

test("opened, a step's thought text is first; the turn's last thought keeps its row 36q", async () => {
  const step = rows().nth(3);
  const button = step.locator(".tool-tick").first();
  await button.click();
  const first = await step.evaluate((node) => node.querySelector(".tool-thought + .tool-detail") ? node.querySelector(".tool-thought").textContent : "");
  assert.match(first, /^Step \d+: I decide what to do next\.$/);
  await button.click();
});

test("the chat closed and reopened draws the same 36q", async () => {
  const fold = turn();
  await fold.scrollIntoViewIfNeeded();
  const toggle = fold.locator(".chat-work-summary-toggle");
  if (await toggle.getAttribute("aria-expanded") !== "true") await toggle.click();
  const before = await fold.locator(".chat-work-rows > *").count();
  const beforeClasses = await fold.locator(".chat-work-rows > *").evaluateAll((nodes) => nodes.map((node) => node.className));
  await harness.stop();
  await open(true);
  const reopened = turn();
  await reopened.waitFor();
  await reopened.locator(".chat-work-summary-toggle").click();
  for (let tries = 0; tries < 100 && await reopened.locator(".chat-work-rows > *").count() !== before; tries++) await page.waitForTimeout(100);
  assert.equal(await reopened.locator(".chat-work-rows > *").count(), before);
  assert.deepEqual(await reopened.locator(".chat-work-rows > *").evaluateAll((nodes) => nodes.map((node) => node.className)), beforeClasses);
});

test("one background command used as start, wait, read, read, kill is one row; opened, five calls 36q", async () => {
  await send("step list fixture command");
  await openTurn();
  const command = turn().locator(".chat-work-command").first();
  await command.waitFor({ timeout: 30000 });
  await page.waitForFunction(() => [...document.querySelectorAll(".chat-work-command summary")].some((node) => /running/.test(node.textContent)), null, { timeout: 30000 });
  await capture("command-live");
  await done();
  await openTurn();
  assert.match((await rowTexts()).at(-1), /^▸?Thought/i, "the turn's last thought keeps its row");
  assert.equal(await turn().locator(".chat-work-command").count(), 1);
  assert.doesNotMatch(await command.locator("summary").textContent(), /running/);
  await command.locator("summary").click();
  await command.locator(".tool-tick").nth(4).waitFor();
  const calls = await command.locator(".tool-tick").evaluateAll((nodes) => nodes.map((node) => node.textContent.replace(/\s+/g, " ").trim()));
  assert.equal(calls.length, 5, calls.join("\n"));
  assert.ok(calls.every((text) => /\d/.test(text)), "each call shows its own time");
});

test("a live turn merges three consecutive edits of one file as they happen 36q", async () => {
  await send("step list fixture edits");
  await openTurn();
  const seen = new Set();
  for (let tries = 0; tries < 200 && !seen.has(3); tries++) {
    const text = (await rowTexts()).join("\n");
    const count = /Edited steps\.txt (\d) times/.exec(text)?.[1];
    if (count) seen.add(Number(count));
    await page.waitForTimeout(50);
  }
  assert.ok(seen.has(2) && seen.has(3), `merged counts seen while running: ${[...seen]}`);
  await done();
});

test("sixty rows show thirty and 30 earlier steps; opened, all, and a new step keeps his place 36q", async () => {
  await send("step list fixture long 61");
  await openTurn();
  const earlier = turn().locator(".chat-work-earlier");
  await page.waitForFunction(() => /^30 earlier steps$/.test([...document.querySelectorAll("#chat-log .chat-work-earlier .chat-work-phrase")].at(-1)?.textContent || ""), null, { timeout: 120000 });
  assert.equal(await rows().count(), 31, "thirty rows and the earlier row");
  await earlier.click();
  assert.equal(await turn().locator(".chat-work-earlier").count(), 0);
  assert.ok(await rows().count() >= 60);
  const held = turn().locator(".chat-work-rows > *").nth(10);
  const before = (await held.boundingBox()).y;
  await done();
  const after = (await held.boundingBox()).y;
  assert.ok(Math.abs(after - before) <= 1, `the row he looked at moved ${after - before} px`);
  assert.equal(await turn().locator(".chat-work-summary-toggle").getAttribute("aria-expanded"), "true");
});

test("a 400-step turn opened draws thirty rows and one earlier row 36q", async () => {
  await send("step list fixture long 400");
  await done();
  await openTurn();
  // the page holds its newest 350 history entries (bus.js historyWindowEntries); the earlier row counts what it holds
  assert.match(await turn().locator(".chat-work-earlier .chat-work-phrase").textContent(), /^\d+ earlier steps$/);
  assert.equal(await rows().count(), 31);
  await capture("400-steps");
});
