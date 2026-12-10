// Item 36k: a file change belongs to the step that made it. With the turn's caret closed a
// running turn shows only its working line; opened, each step has its change under it; a
// finished turn's head counts the files; a reopened chat draws the same. The real app with
// the stand-in model.
//   AGENTB_APP=<folder with Agent_b.exe> node --test tests/file-change-step-acceptance.mjs
// AGENTB_STEP_OUT=<folder> keeps the captures and measurements there; AGENTB_WEB_ROOT=<folder>
// serves another copy of the pages (W0 ran it against the released ones).
import assert from "node:assert/strict";
import { mkdir, mkdtemp, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { after, before, test } from "node:test";
import { start } from "./ui-harness.mjs";

const app = resolve(process.env.AGENTB_APP || ".");
const webRoot = resolve(process.env.AGENTB_WEB_ROOT || ".");
const out = process.env.AGENTB_STEP_OUT ? resolve(process.env.AGENTB_STEP_OUT) : "";
const evidence = {};
let harness, page, data;

const open = async (reuseConfig = false) => {
  harness = await start({ exe: join(app, "Agent_b.exe"), appRoot: webRoot, data, reuseConfig, contextSize: 262144, reportedContext: 262144, viewport: { width: 1280, height: 860 }, configure: (config) => { config.connections[0].request_timeout_s = 30; } });
  page = await harness.context.newPage();
  await page.goto(`${harness.base}/chat`, { waitUntil: "domcontentloaded" });
  await page.locator("#chat-task").waitFor();
};

before(async () => {
  data = join(await mkdtemp(join(tmpdir(), "agentb-36k-")), "data");
  await open();
});

after(async () => {
  if (out) {
    await mkdir(out, { recursive: true });
    await writeFile(join(out, "36k-steps.json"), JSON.stringify(evidence, null, 2));
  }
  await harness?.stop();
});

const capture = async (name) => { if (out) await page.screenshot({ path: join(out, `36k-${name}-1280x860.png`) }); };

// the edits finished in the newest turn: the stand-in model is asked again after each one
async function toolResults() {
  const asks = harness.modelRequests.filter((request) => request.stream && /^edits fixture/.test(String([...(request.messages || [])].reverse().find((message) => message.role === "user")?.content || "")));
  const last = asks.at(-1)?.messages || [];
  return last.slice(last.findLastIndex((message) => message.role === "user") + 1).filter((message) => message.role === "tool").length;
}

async function until(check, what, timeout = 20000) {
  for (const end = Date.now() + timeout; Date.now() < end; await new Promise((done) => setTimeout(done, 50))) if (await check()) return;
  throw new Error(`timed out waiting for ${what}`);
}

const running = async () => Object.values((await harness.getState()).sessions || {}).some((session) => session?.run?.status === "running");

// What the newest turn shows: its visible change blocks, whether each sits directly under a
// step row, the head's sentence, and whether anything visible sits below the working line.
const turn = (at = -1) => page.evaluate((at) => {
  const visible = (node) => { const box = node.getBoundingClientRect(); return node.getClientRects().length > 0 && box.height > 0; };
  const fold = [...document.querySelectorAll("#chat-log .chat-work-fold")].at(at);
  const head = fold?.querySelector(".chat-work-summary");
  const blocks = [...(fold?.querySelectorAll(".chat-file-changes") || [])].filter(visible);
  const response = fold?.closest(".chat-response") || fold?.parentElement;
  const headBottom = head?.getBoundingClientRect().bottom ?? 0;
  const below = response ? [...response.querySelectorAll("*")].filter((node) => !head.contains(node) && !node.contains(head) && node.children.length === 0 && visible(node) && node.getBoundingClientRect().top >= headBottom - 1).map((node) => `${node.className || node.tagName}: ${node.textContent.trim().slice(0, 40)}`) : [];
  return {
    open: fold?.querySelector(".chat-work-summary-toggle")?.getAttribute("aria-expanded") === "true",
    head: fold?.querySelector(".chat-work-status")?.textContent.trim() || "",
    blocks: blocks.length,
    // directly under a step's row: in the step list, or in a folded row's own steps
    underStep: blocks.map((block) => !!block.parentElement?.closest(".chat-work-rows") && !!block.previousElementSibling?.matches(".chat-work-row, :has(> .chat-work-row), :has(> summary > .chat-work-row), .chat-response-step")),
    where: blocks.map((block) => `${block.parentElement?.className}|${block.previousElementSibling?.tagName}.${block.previousElementSibling?.className}`),
    repeats: fold ? [...fold.querySelectorAll("details.chat-work-repeat")].map((row) => `${row.open}:${row.querySelector("summary")?.textContent.trim().slice(0, 40)}`) : [],
    text: blocks.map((block) => block.innerText.split("\n").filter(Boolean).slice(0, 3)),
    below,
    // anywhere in the chat, not only this turn
    allBlocks: [...document.querySelectorAll("#chat-log .chat-file-changes")].filter(visible).length,
  };
}, at);

const toggle = (at = -1) => page.locator("#chat-log .chat-work-summary-toggle").nth(at).click();
// steps of the same kind in a row fold into one "<step> 3 times" row once the turn has more;
// its own steps, and their changes, are one click under it
const openRepeats = async (at = -1) => {
  for (const row of await page.locator("#chat-log .chat-work-fold").nth(at).locator("details.chat-work-repeat:not([open]) > summary").all()) await row.click();
  // the folded row's steps are drawn on the next frame
  await page.waitForTimeout(200);
};

test("a running turn with its caret closed shows only the working line 36k", async () => {
  await page.locator("#chat-task").fill("edits fixture 3 6 step 1500 wait 6000");
  await page.locator("#chat-task").press("Enter");
  await until(async () => await toolResults() >= 2, "two edits");
  await page.waitForTimeout(300);
  const seen = await turn();
  evidence.runningClosed = seen;
  await capture("running-closed");
  assert.equal(seen.open, false);
  assert.equal(seen.allBlocks, 0, JSON.stringify(seen));
  assert.deepEqual(seen.below, [], "nothing of the turn below the working line");
});

test("opened while running, each edit has its change under its step and a new one joins its own 36k", async () => {
  await toggle();
  await openRepeats();
  const two = await turn();
  evidence.runningOpen = two;
  assert.equal(two.open, true);
  assert.equal(two.blocks, 2, JSON.stringify(two));
  assert.deepEqual(two.underStep, [true, true]);
  await until(async () => await toolResults() >= 3, "the third edit");
  // the third edit folds the two before it into one row; it opens again as he opened it
  await until(async () => { await openRepeats(); return (await turn()).blocks === 3; }, "the third change");
  const three = await turn();
  evidence.runningOpenThird = three;
  await capture("running-open");
  assert.deepEqual(three.underStep, [true, true, true]);
  assert.match(three.text[2].join(" "), /notes\.txt/);
});

test("a finished turn, closed, counts the files in its head and shows no change; opened, the changes under their steps 36k", async () => {
  await until(async () => !(await running()), "the turn to finish");
  await page.locator("#chat-log").getByText("edits fixture done").waitFor();
  if ((await turn()).open) await toggle();
  const closed = await turn();
  evidence.finishedClosed = closed;
  await capture("finished-closed");
  assert.equal(closed.blocks, 0);
  // the first write created the file; the next two changed it: one file
  assert.match(closed.head, /created a file/);
  assert.doesNotMatch(closed.head, /files/);
  await toggle();
  await openRepeats();
  const opened = await turn();
  evidence.finishedOpen = opened;
  assert.deepEqual(opened.underStep, [true, true, true]);
  await toggle();
});

test("a whole-file write of 24 KB shows its counts and first lines, never only a notice 36k", async () => {
  await page.locator("#chat-task").fill("edits fixture 2 410 rewrite");
  await page.locator("#chat-task").press("Enter");
  await until(async () => await page.locator("#chat-log").getByText("edits fixture done").count() >= 2, "the second answer").catch(async (error) => { await capture("large-timeout"); throw error; });
  await until(async () => !(await running()), "the turn to finish");
  await toggle();
  await openRepeats();
  const seen = await turn();
  evidence.large = seen;
  await page.locator("#chat-log .chat-file-changes").last().scrollIntoViewIfNeeded();
  await capture("large-write");
  evidence.largeAnswers = await page.locator("#chat-log").getByText("edits fixture done").count();
  assert.equal(seen.blocks, 2);
  assert.match(seen.text[0].join(" "), /New file · 410 lines/);
  const second = await page.locator("#chat-log .chat-file-changes").last().innerText();
  assert.match(second, /\+410 −410 lines · first \d+ kept/);
  assert.match(second, /Show \d+ more lines/);
  assert.doesNotMatch(second, /exceeds the capture limit/);
});

test("the chat reopened from its journal draws the same 36k", async () => {
  await harness.stop();
  await open(true);
  await page.locator("#chat-log").getByText("edits fixture done").first().waitFor({ timeout: 15000 });
  const closed = await turn(0);
  evidence.reopenedClosed = closed;
  assert.equal(closed.open, false);
  assert.equal(closed.allBlocks, 0);
  assert.match(closed.head, /created a file/);
  await toggle(0);
  await openRepeats(0);
  const opened = await turn(0);
  evidence.reopenedOpen = opened;
  assert.deepEqual(opened.underStep, [true, true, true]);
  assert.deepEqual(opened.text.map((lines) => lines[0]), ["notes.txt", "notes.txt", "notes.txt"]);
});

test("two edits in a large Kotlin source retain separate live and reopened receipts", async () => {
  const sessions = Object.values((await harness.getState()).sessions);
  const workspace = sessions.find((session) => !session.closed)?.workspace;
  assert.ok(workspace && resolve(workspace).toLowerCase().startsWith(resolve(data).toLowerCase() + (process.platform === "win32" ? "\\" : "/")), "fixture must be inside the isolated data root");
  await writeFile(join(workspace, "Fixture.kt"), "// context\r\n".repeat(8360) + "val count = 1\r\n");
  await page.locator("#chat-task").fill("edit large Kotlin fixture");
  await page.locator("#chat-task").press("Enter");
  await page.locator("#chat-log").getByText("large edits finished").first().waitFor();
  for (const stage of ["live", "reopened"]) {
    if (stage === "reopened") {
      await harness.stop(); await open(true);
      await page.locator("#chat-log").getByText("large edits finished").first().waitFor();
    }
    if (!(await turn()).open) await toggle();
    await openRepeats();
    const blocks = page.locator("#chat-log .chat-work-fold").last().locator(".chat-file-changes");
    await until(async () => await blocks.count() === 2, "two nested edit receipts");
    for (let i = 0; i < 2; i++) {
      const text = await blocks.nth(i).innerText();
      assert.match(text, /Fixture.kt/);
      assert.match(text, new RegExp("val count = " + (i + 1)));
      assert.match(text, new RegExp("val count = " + (i + 2)));
    }
    await blocks.last().scrollIntoViewIfNeeded();
    await capture("large-source-" + stage);
  }
});
