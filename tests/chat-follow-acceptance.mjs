// Item 36h: a running chat stays on its newest row until he scrolls away himself. The real app
// with the stand-in model running a short command a step, with narration, at a steady pace; each
// path that could let go of the bottom is driven as a person drives it, and afterwards the chat
// must still follow, show its newest row whole above the message box, and show no arrow.
//   AGENTB_APP=<folder with Agent_b.exe> node --test tests/chat-follow-acceptance.mjs
// AGENTB_FOLLOW_OUT=<folder> writes the measurements (and a capture) there.
import assert from "node:assert/strict";
import { mkdir, mkdtemp, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { after, before, test } from "node:test";
import { sleep, start } from "./ui-harness.mjs";

const app = resolve(process.env.AGENTB_APP || ".");
const out = process.env.AGENTB_FOLLOW_OUT ? resolve(process.env.AGENTB_FOLLOW_OUT) : "";
const results = [];
let harness, page, sessionID, otherID;

const post = (path, data) => harness.context.request.post(`${harness.base}${path}`, { data, headers: { "X-AgentB-Mutation-Token": harness.mutationToken } });

// what he sees: following (no arrow), the gap to the bottom, and whether the newest row ends
// inside the transcript's visible area — above its bottom edge and above the message box
function measure() {
  const log = document.getElementById("chat-log"), jump = document.getElementById("chat-jump");
  const box = log.getBoundingClientRect(), style = getComputedStyle(log);
  const scale = box.height / log.offsetHeight || 1;
  const visibleBottom = box.bottom - (parseFloat(style.borderBottomWidth) || 0) * scale;
  const composer = document.getElementById("chat-composer")?.getBoundingClientRect();
  const limit = Math.min(visibleBottom, composer && composer.height ? composer.top : Infinity);
  const rows = [...log.querySelectorAll(":scope > *, .chat-work-rows > *, .chat-live-status")].filter((node) => node.getClientRects().length && getComputedStyle(node).visibility !== "hidden");
  const lastBottom = Math.max(...rows.map((node) => node.getBoundingClientRect().bottom));
  return { follow: jump.hidden, gap: +(log.scrollHeight - log.clientHeight - log.scrollTop).toFixed(2), lastBottom: +lastBottom.toFixed(2), limit: +limit.toFixed(2), inside: lastBottom <= limit + 1, scrollable: log.scrollHeight > log.clientHeight + 40 };
}

async function settle(ms = 1500) { await sleep(ms); return page.evaluate(measure); }

// each path starts from following, as he would be: the arrow, if it shows, puts him back
async function following() {
  if (!(await page.locator("#chat-jump").evaluate((node) => node.hidden))) await page.locator("#chat-jump").click();
  return settle(800);
}

async function running() {
  const state = await harness.getState();
  return state.sessions[sessionID]?.run?.status === "running";
}

async function record(path, before, afterwards) {
  results.push({ path, before, after: afterwards });
  assert.ok(await running(), `${path}: the run was still going when measured`);
  assert.ok(before.follow, `${path}: following before`);
  assert.ok(afterwards.follow, `${path}: still following after (gap ${afterwards.gap})`);
  assert.ok(afterwards.inside, `${path}: the newest row ends at ${afterwards.lastBottom}, past ${afterwards.limit}`);
}

before(async () => {
  const temp = await mkdtemp(join(tmpdir(), "agentb-36h-"));
  harness = await start({ exe: join(app, "Agent_b.exe"), appRoot: resolve("."), data: join(temp, "data"), viewport: { width: 1280, height: 860 },
    configure: (config) => { config.run.max_turns = 400; config.run.cycle_window = 0; config.connections[0].request_timeout_s = 10; } });
  sessionID = Object.keys(harness.initial.sessions)[0];
  const created = await post("/api/sessions", { label: "Other chat" });
  const body = await created.json();
  otherID = body.id || body.session?.id || body.session_id;
  page = await harness.context.newPage();
  await page.goto(`${harness.base}/chat`, { waitUntil: "domcontentloaded" });
  await page.locator(`.chat-list-row[data-session="${sessionID}"] .chat-list-name`).click();
  await page.locator("#chat-composer").waitFor({ state: "attached" });
  assert.ok((await post("/api/message", { session_id: sessionID, text: "follow fixture 400 450" })).ok());
  // the run's steps open, as he had them
  const fold = page.locator(".chat-work-summary-toggle").last();
  await fold.waitFor();
  if ((await fold.getAttribute("aria-expanded")) !== "true") await fold.click();
  // wait until the transcript is taller than its window
  for (let tries = 0; tries < 120 && !(await page.evaluate(measure)).scrollable; tries++) await sleep(500);
});

after(async () => {
  if (out) {
    await mkdir(out, { recursive: true });
    await writeFile(join(out, "36h-follow.json"), JSON.stringify(results, null, 2));
  }
  await post("/api/stop", { session_id: sessionID }).catch(() => {});
  await harness?.stop();
});

test("path 1: rows arriving within 400 ms of a wheel that ended at the bottom 36h", async () => {
  const before = await following();
  const log = await page.locator("#chat-log").boundingBox();
  await page.mouse.move(log.x + log.width / 2, log.y + log.height / 2);
  for (let index = 0; index < 6; index++) { await page.mouse.wheel(0, 240); await sleep(150); }
  await record("1 wheel then rows", before, await settle());
});

test("path 2: content that grows after its row is placed 36h", async () => {
  const before = await following();
  await page.evaluate(() => {
    const rows = [...document.querySelectorAll("#chat-log .chat-work-rows > *")];
    const grow = document.createElement("div");
    grow.style.height = "0px";
    grow.dataset.growth = "36h";
    (rows.at(-1) || document.querySelector("#chat-log > :last-child")).append(grow);
    // grows after placement with no event of the app's: an image or a font arriving
    setTimeout(() => { grow.style.height = "160px"; }, 50);
  });
  await record("2 growth after placement", before, await settle());
});

test("path 3: a step opened and folded while the run is live 36h", async () => {
  const before = await following();
  // the same row is opened and folded again, however many rows arrive meanwhile
  const row = await page.locator("#chat-log .chat-work-rows .chat-work-row").last().elementHandle();
  await row.click();
  const held = await page.evaluate(measure);
  results.push({ path: "3 while the step is open", after: held });
  assert.equal(held.follow, false, "an opened step holds his place: the arrow shows");
  await sleep(600);
  await row.click();
  await record("3 step opened and folded", before, await settle());
});

test("path 4: the window and the message box resized 36h", async () => {
  const before = await following();
  await page.setViewportSize({ width: 1100, height: 700 });
  await sleep(400);
  await page.setViewportSize({ width: 1280, height: 860 });
  await page.locator("#chat-task").fill("one\ntwo\nthree\nfour\nfive");
  await sleep(400);
  await page.locator("#chat-task").fill("");
  await record("4 window and message box resized", before, await settle());
});

test("path 5: the chat list and Settings opened and closed over it 36h", async () => {
  const before = await following();
  const edge = await page.locator(".chat-list-resize").first().boundingBox();
  if (edge) {
    await page.mouse.move(edge.x + edge.width / 2, edge.y + 40);
    await page.mouse.down(); await page.mouse.move(edge.x - 300, edge.y + 40, { steps: 6 }); await page.mouse.up();
    await sleep(400);
    const handle = await page.locator(".chat-list-handle").boundingBox();
    if (handle) { await page.mouse.move(handle.x + 2, handle.y + 40); await page.mouse.down(); await page.mouse.move(handle.x + 240, handle.y + 40, { steps: 6 }); await page.mouse.up(); }
  }
  await page.evaluate(() => document.dispatchEvent(new CustomEvent("settings.open")));
  await sleep(700);
  await page.evaluate(() => document.dispatchEvent(new CustomEvent("settings.close", { detail: { surface: "chat" } })));
  await record("5 chat list and Settings", before, await settle());
});

test("path 6: a switch to another chat and back 36h", async () => {
  const before = await following();
  await page.locator(`.chat-list-row[data-session="${otherID}"] .chat-list-name`).click();
  await sleep(800);
  await page.locator(`.chat-list-row[data-session="${sessionID}"] .chat-list-name`).click();
  await record("6 switch away and back", before, await settle());
});

test("his own wheel up stops following at once and the transcript stays put 36h", async () => {
  const log = await page.locator("#chat-log").boundingBox();
  await page.mouse.move(log.x + log.width / 2, log.y + log.height / 2);
  await page.mouse.wheel(0, -120);
  const frame = await page.evaluate(() => new Promise((done) => requestAnimationFrame(() => done({ follow: document.getElementById("chat-jump").hidden }))));
  // the wheel's own smooth scroll ends; after that what he is looking at stays where it is on
  // screen (rows inserted above it keep it in place by the browser's scroll anchoring)
  await sleep(500);
  const anchor = await page.evaluate(() => {
    const box = document.getElementById("chat-log").getBoundingClientRect();
    const row = [...document.querySelectorAll("#chat-log .chat-work-rows .chat-work-row")].find((node) => { const rect = node.getBoundingClientRect(); return rect.top >= box.top + box.height / 3 && rect.bottom <= box.bottom - box.height / 3; });
    window.__36hAnchor = row;
    return row ? row.getBoundingClientRect().top : null;
  });
  frame.top = anchor;
  await sleep(1500);
  const later = await page.evaluate(() => ({ follow: document.getElementById("chat-jump").hidden, top: window.__36hAnchor?.isConnected ? window.__36hAnchor.getBoundingClientRect().top : null }));
  results.push({ path: "wheel up", frame, later });
  assert.equal(frame.follow, false, "following stopped within a frame");
  assert.ok(frame.top !== null && later.top !== null && Math.abs(later.top - frame.top) <= 1, `what he was looking at moved from ${frame.top} to ${later.top}`);
  // the arrow resumes following
  await page.locator("#chat-jump").click();
  const resumed = await settle(1200);
  results.push({ path: "arrow back", after: resumed });
  assert.ok(resumed.follow && resumed.inside, "the arrow resumes following");
  if (out) await page.screenshot({ path: join(out, "36h-mid-run-1280x860.png") });
});

// (d) and check 4: at each display scale a 200-step live run ends with its newest row whole in
// view and no arrow; the largest gap to the bottom seen while following is the rounding a
// scaled window produces, and it must not read as having scrolled away.
test("at 100, 125, 150 and 175 percent a 200-row live run ends on its newest row 36h", async () => {
  await post("/api/stop", { session_id: sessionID });
  for (const scale of [1, 1.25, 1.5, 1.75]) {
    const created = await post("/api/sessions", { label: `Scale ${scale}` });
    const made = await created.json();
    const id = made.id || made.session?.id || made.session_id;
    const context = await harness.browser.newContext({ viewport: { width: 1280, height: 860 }, deviceScaleFactor: scale });
    const scaled = await context.newPage();
    await scaled.goto(`${harness.base}/chat`, { waitUntil: "domcontentloaded" });
    await scaled.locator(`.chat-list-row[data-session="${id}"] .chat-list-name`).click();
    await scaled.locator("#chat-composer").waitFor({ state: "attached" });
    await scaled.evaluate(() => {
      window.__36hGaps = { max: 0, lost: 0 };
      const log = document.getElementById("chat-log"), jump = document.getElementById("chat-jump");
      const sample = () => {
        const gap = log.scrollHeight - log.clientHeight - log.scrollTop;
        if (jump.hidden) window.__36hGaps.max = Math.max(window.__36hGaps.max, gap);
        else window.__36hGaps.lost++;
        requestAnimationFrame(sample);
      };
      requestAnimationFrame(sample);
    });
    assert.ok((await post("/api/message", { session_id: id, text: "follow fixture 200 5 list" })).ok());
    const fold = scaled.locator(".chat-work-summary-toggle").last();
    await fold.waitFor();
    if ((await fold.getAttribute("aria-expanded")) !== "true") await fold.click();
    for (let tries = 0; tries < 240; tries++) {
      const state = await harness.getState();
      if (state.sessions[id]?.run?.status === "idle" && (state.sessions[id]?.chat || []).length) break;
      await sleep(500);
    }
    const end = await (async () => { await sleep(1200); return scaled.evaluate(measure); })();
    const gaps = await scaled.evaluate(() => window.__36hGaps);
    results.push({ path: `scale ${scale * 100}%`, after: end, largest_gap_following: +gaps.max.toFixed(3), frames_not_following: gaps.lost });
    await context.close();
    assert.ok(end.follow && end.inside, `at ${scale * 100}% the run ended at ${JSON.stringify(end)}`);
    assert.equal(gaps.lost, 0, `at ${scale * 100}% following was lost for ${gaps.lost} frames`);
  }
});
