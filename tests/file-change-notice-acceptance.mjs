// Item 36c: in a folder of 200 tracked files, read-only commands show nothing under them; a
// command that edits a file shows the file and, once in the chat, how much was compared. The
// real app with the stand-in model.
//   AGENTB_APP=<folder with Agent_b.exe> node --test tests/file-change-notice-acceptance.mjs
// AGENTB_NOTICE_OUT=<folder> keeps the captures and measurements there.
import assert from "node:assert/strict";
import { execFile } from "node:child_process";
import { mkdir, mkdtemp, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { promisify } from "node:util";
import { after, before, test } from "node:test";
import { start } from "./ui-harness.mjs";

const run = promisify(execFile);
const app = resolve(process.env.AGENTB_APP || ".");
const out = process.env.AGENTB_NOTICE_OUT ? resolve(process.env.AGENTB_NOTICE_OUT) : "";
const evidence = {};
const notices = ["Folder changes observed during command", "Partial file comparison · some changes may be missing"];
let harness, page, tracked = 0;

before(async () => {
  const temp = await mkdtemp(join(tmpdir(), "agentb-36c-"));
  harness = await start({ exe: join(app, "Agent_b.exe"), appRoot: resolve("."), data: join(temp, "data"), viewport: { width: 1280, height: 860 }, configure: (config) => { config.connections[0].request_timeout_s = 30; } });
  page = await harness.context.newPage();
  await page.goto(`${harness.base}/chat`, { waitUntil: "domcontentloaded" });
  await page.locator("#chat-task").waitFor();
  // the chat is made, then its own folder becomes a repository of 200 tracked files
  await ask("hello");
  const state = await harness.getState();
  const folder = Object.values(state.sessions).find((session) => session?.workspace)?.workspace;
  assert.ok(folder, "the chat has a folder");
  await mkdir(folder, { recursive: true });
  for (let index = 0; index < 200; index++) await writeFile(join(folder, `file-${String(index).padStart(3, "0")}.txt`), `line ${index}\n`);
  for (const args of [["init", "-q"], ["add", "."]]) await run("git", args, { cwd: folder, windowsHide: true });
  // the app keeps a file of its own there too; the comparison counts what Git tracks
  tracked = (await run("git", ["ls-files"], { cwd: folder, windowsHide: true })).stdout.split("\n").filter(Boolean).length;
});

after(async () => {
  if (out) {
    await mkdir(out, { recursive: true });
    await writeFile(join(out, "36c-notices.json"), JSON.stringify(evidence, null, 2));
  }
  await harness?.stop();
});

async function ask(message) {
  const before = await page.locator("#chat-log .chat-response").count();
  await page.locator("#chat-task").fill(message);
  await page.locator("#chat-task").press("Enter");
  await page.waitForFunction((count) => document.querySelectorAll("#chat-log .chat-response").length > count, before, { timeout: 15000 });
  for (let tries = 0; tries < 300; tries++) {
    const state = await harness.getState();
    if (Object.values(state.sessions || {}).every((session) => session?.run?.status !== "running")) break;
    await new Promise((done) => setTimeout(done, 100));
  }
  // open the newest turn's steps, where a result's file changes are drawn
  const summary = page.locator("#chat-log .chat-work-summary-toggle").last();
  if (await summary.count() && await summary.getAttribute("aria-expanded") !== "true") await summary.click();
  await page.waitForTimeout(150);
  return page.locator("#chat-log .chat-response").last();
}

const fileChangeLines = (turn) => turn.locator(".chat-file-changes .chat-file-change-note, .chat-file-changes strong").allInnerTexts();

// the comparison's record is still journaled for each command
const journaled = () => harness.getState().then((state) => Object.values(state.sessions).flatMap((session) => session.chat || []).filter((entry) => Array.isArray(entry.result?.file_changes)).map((entry) => entry.result.file_changes));

test("three read-only commands in a folder of 200 tracked files show no notice 36c", async () => {
  const turn = await ask("commands fixture 3");
  const shown = await fileChangeLines(turn);
  const text = await page.locator("#chat-log").innerText();
  evidence.readOnly = { shown, journaled: await journaled() };
  await turn.scrollIntoViewIfNeeded();
  if (out) { await mkdir(out, { recursive: true }); await page.screenshot({ path: join(out, "36c-read-only-1280x860.png") }); }
  assert.deepEqual(shown, []);
  for (const notice of notices) assert.equal(text.includes(notice), false, `"${notice}" is shown`);
  assert.equal(await page.locator("#chat-log .chat-file-changes").count(), 0);
});

test("an edit shows the file and the comparison once; a second edit shows no second line 36c", async () => {
  const first = await fileChangeLines(await ask("commands fixture 1 edit first"));
  if (out) await page.screenshot({ path: join(out, "36c-first-edit-1280x860.png") });
  const second = await fileChangeLines(await ask("commands fixture 1 edit second"));
  evidence.edits = { first, second };
  assert.equal(first[0], "Folder changes observed during command");
  assert.ok(first.includes("file-007.txt"));
  assert.match(first.at(-1), new RegExp(`^Compared 128 of ${tracked} files; changes to the others are not shown$`));
  evidence.tracked = tracked;
  assert.deepEqual(second, ["Folder changes observed during command", "file-007.txt"], "the second edit: the heading and the file, no second line");
});
