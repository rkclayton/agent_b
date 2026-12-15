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

// the chat list shows its chats inside folders; open them so the row can be clicked
async function openChat(target, id) {
  await target.locator(".chat-list-folder").evaluateAll((folders) => folders.forEach((folder) => { folder.open = true; }));
  await target.locator(`.chat-list-row[data-session="${id}"] .chat-list-name`).first().click();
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
  harness = await start({ exe: join(app, "Agent_b.exe"), appRoot: resolve("."), data: join(temp, "data"), viewport: { width: 1280, height: 860 }, browserArgs: ["--enable-smooth-scrolling"],
    configure: (config) => { config.run.max_turns = 400; config.run.cycle_window = 0; config.connections[0].request_timeout_s = 120; } });
  sessionID = Object.keys(harness.initial.sessions)[0];
  const created = await post("/api/sessions", { label: "Other chat" });
  const body = await created.json();
  otherID = body.id || body.session?.id || body.session_id;
  // an empty chat is not listed: each gets its first message before it is clicked
  assert.ok((await post("/api/message", { session_id: otherID, text: "follow fixture 0 1" })).ok());
  assert.ok((await post("/api/message", { session_id: sessionID, text: "follow fixture 400 450" })).ok());
  page = await harness.context.newPage();
  await page.goto(`${harness.base}/chat`, { waitUntil: "domcontentloaded" });
  await openChat(page, sessionID);
  await page.locator("#chat-composer").waitFor({ state: "attached" });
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
  await openChat(page, otherID);
  await sleep(800);
  await openChat(page, sessionID);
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
    assert.ok((await post("/api/message", { session_id: id, text: "follow fixture 200 5 list" })).ok());
    await scaled.goto(`${harness.base}/chat`, { waitUntil: "domcontentloaded" });
    await openChat(scaled, id);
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

// Item 389: once he scrolls up, nothing but his scroll back down, the arrow or a send brings the
// newest row back, while thinking or answer text streams. The live row is grown every 16 ms, as
// a row the agent is writing grows, so every size change has its chance to pull him back.
const smooth = (frames) => page.evaluate(async (frames) => {
  const log = document.getElementById("chat-log");
  log.dispatchEvent(new WheelEvent("wheel", { deltaY: frames.reduce((a, b) => a + b, 0), bubbles: true }));
  let expected = log.scrollTop;
  for (const step of frames) {
    await new Promise((done) => requestAnimationFrame(done));
    if (Math.abs(log.scrollTop - expected) > 0.5) return;
    log.scrollTop += step;
    expected = log.scrollTop;
  }
}, frames);
const inputs389 = {
  // the window scrolls a wheel notch or a trackpad flick smoothly, a little each frame, and drops
  // the rest of it when something else moves the transcript; headless does not, so it is done here
  "smooth wheel notch, as the window scrolls it": () => smooth([-1, -2, -4, -8, -14, -20, -22, -20, -14, -9, -4, -2]),
  "smooth trackpad flick with momentum": () => smooth([-1, -1, -1, -2, -3, -5, -6, -5, -4, -3, -2, -1, -1, -1]),
  "wheel one notch": async () => { await page.mouse.wheel(0, -120); },
  "wheel three notches": async () => { for (let i = 0; i < 3; i++) { await page.mouse.wheel(0, -120); await sleep(40); } },
  "trackpad small steps with momentum": async () => { for (const d of [-1, -1, -2, -3, -6, -9, -7, -5, -3, -2, -1, -1]) { await page.mouse.wheel(0, d); await sleep(16); } },
  "PageUp": async () => { await page.locator("#chat-log").focus(); await page.keyboard.press("PageUp"); },
  // the scrollbar: a held pointer on the transcript itself, moved up a pixel at a time
  "scrollbar drag": async () => {
    await page.evaluate(async () => {
      const log = document.getElementById("chat-log");
      log.dispatchEvent(new PointerEvent("pointerdown", { bubbles: true }));
      for (let i = 0; i < 12; i++) { log.scrollTop -= 1 + i; await new Promise((done) => requestAnimationFrame(done)); }
      window.dispatchEvent(new PointerEvent("pointerup"));
    });
  },
};

async function streaming(mode) {
  await post("/api/stop", { session_id: sessionID });
  for (let tries = 0; tries < 80 && await running(); tries++) await sleep(250);
  await page.bringToFront();
  assert.ok((await post("/api/message", { session_id: sessionID, text: `stream fixture ${mode} 120 20` })).ok());
  await sleep(1500);
  await page.evaluate(() => {
    clearInterval(window.__389grow);
    const log = document.getElementById("chat-log");
    window.__389grow = setInterval(() => { const pad = document.getElementById("grow-389") || log.lastElementChild.appendChild(Object.assign(document.createElement("div"), { id: "grow-389" })); pad.style.height = `${(parseFloat(pad.style.height) || 0) + 1}px`; }, 16);
  });
}

// where the row in the middle of his view sits on screen: what he is reading, not scrollTop, which
// the browser moves to keep it still when something above it changes size
const position = (pick = false) => page.evaluate((pick) => {
  const log = document.getElementById("chat-log"), box = log.getBoundingClientRect();
  if (pick || !window.__389row?.isConnected) window.__389row = [...log.children].find((row) => { const r = row.getBoundingClientRect(); return r.bottom > box.top + box.height / 2; });
  return { top: window.__389row ? window.__389row.getBoundingClientRect().top : null, picked: pick, gap: log.scrollHeight - log.clientHeight - log.scrollTop, arrow: !document.getElementById("chat-jump").hidden };
}, pick);

for (const mode of ["think", "answer"]) {
  test(`scrolled up during streamed ${mode} text, the transcript stays for 30 s whatever the input 389`, async () => {
    await streaming(mode);
    const box = await page.locator("#chat-log").boundingBox();
    for (const [name, act] of Object.entries(inputs389)) {
      await following();
      await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
      await act();
      await sleep(300);
      const start = await position(true);
      assert.ok(start.arrow && start.gap > 0.5, `${mode}, ${name}: following stopped (${JSON.stringify(start)})`);
      for (let t = 0; t < 10; t++) {
        await sleep(600);
        const now = await position();
        assert.ok(now.arrow && now.top !== null && Math.abs(now.top - start.top) <= 1, `${mode}, ${name}: moved from ${start.top} to ${now.top} after ${(t + 1) * 0.6} s`);
      }
      results.push({ path: `389 ${mode} ${name}`, start });
    }
    assert.ok(await running(), `${mode}: still streaming at the end`);
  });
}

test("scrolling back to the bottom, the arrow and a send each resume following 389", async () => {
  await streaming("think");
  const box = await page.locator("#chat-log").boundingBox();
  // back over the transcript before each wheel: the arrow it clicks sits where the mouse was
  const over = () => page.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
  const resumed = async (how) => { await sleep(1500); const now = await position(); assert.ok(!now.arrow && now.gap <= 2, `${how}: following again (${JSON.stringify(now)})`); };
  await following();
  await over();
  await page.mouse.wheel(0, -360); await sleep(300);
  for (let i = 0; i < 8; i++) { await page.mouse.wheel(0, 120); await sleep(40); }
  await resumed("scrolling back down");
  await over();
  await page.mouse.wheel(0, -360); await sleep(300);
  await page.locator("#chat-jump").click();
  await resumed("the arrow");
  await over();
  await page.mouse.wheel(0, -360); await sleep(300);
  await page.locator("#chat-composer textarea").fill("a note while it works");
  await page.keyboard.press("Enter");
  await resumed("a send");
  await page.evaluate(() => clearInterval(window.__389grow));
});

// Item 38a: no "earlier:" row. Scrolling to the top loads older rows and keeps the row he was
// reading where it was; a chat whose loaded rows cannot scroll loads older ones on its own.
test("a long chat has no earlier row, and older rows come by scrolling or on their own 38a", async () => {
  await post("/api/stop", { session_id: sessionID });
  const chat = async (label, messages) => {
    const made = await (await post("/api/sessions", { label })).json();
    const id = made.id || made.session?.id || made.session_id;
    for (const text of messages) {
      assert.ok((await post("/api/message", { session_id: id, text })).ok());
      await sleep(300);
      for (let tries = 0; tries < 400 && (await harness.getState()).sessions[id]?.run?.status === "running"; tries++) await sleep(250);
    }
    return id;
  };
  const rows = await chat("Many short turns", Array.from({ length: 32 }, () => "follow fixture 0 1"));
  const steps = await chat("One long turn", ["follow fixture 60 1"]);
  await page.reload({ waitUntil: "domcontentloaded" });
  const view = () => page.evaluate(() => { const log = document.getElementById("chat-log"); return { earlier: !!document.querySelector(".chat-earlier") || /earlier: \d+ entries/.test(log.textContent), scrollable: log.scrollHeight > log.clientHeight + 1 }; });
  const earlierPages = [];
  page.on("request", (request) => { const url = request.url(); if (/\/history\?before=\d+/.test(url)) earlierPages.push(url); });

  await openChat(page, rows);
  await sleep(1500);
  assert.equal((await view()).earlier, false, "no earlier row");
  const box = await page.locator("#chat-log").boundingBox();
  await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
  for (let i = 0; i < 40 && await page.evaluate(() => document.getElementById("chat-log").scrollTop > 0); i++) { await page.mouse.wheel(0, -600); await sleep(60); }
  const before = await page.evaluate(() => { const log = document.getElementById("chat-log"), top = log.getBoundingClientRect().top; window.__38a = [...log.children].find((row) => row.getBoundingClientRect().bottom > top + 40); return window.__38a?.getBoundingClientRect().top; });
  await page.mouse.wheel(0, -120);
  await sleep(1500);
  const after = await page.evaluate(() => window.__38a?.isConnected ? window.__38a.getBoundingClientRect().top : null);
  results.push({ path: "38a scroll to top", before, after, pages: earlierPages.length });
  assert.ok(earlierPages.some((url) => url.includes(encodeURIComponent(rows))), "scrolling to the top loaded older rows");
  assert.ok(after !== null && Math.abs(after - before) <= 2, `the row he was reading moved from ${before} to ${after}`);
  assert.equal((await view()).earlier, false, "still no earlier row");

  earlierPages.length = 0;
  await openChat(page, steps);
  await sleep(1500);
  for (let tries = 0; tries < 40 && !earlierPages.some((url) => url.includes(encodeURIComponent(steps))); tries++) await sleep(250);
  await sleep(1500);
  const short = await view();
  results.push({ path: "38a short chat", short });
  assert.equal(short.earlier, false, "no earlier row in the short chat");
  assert.ok(earlierPages.some((url) => url.includes(encodeURIComponent(steps))), "the short chat loaded older rows on its own");
  assert.ok(short.scrollable || /before=(\d+)/.exec(earlierPages.at(-1))?.[1] <= 50, `the short chat filled until it can scroll or reached its start (${earlierPages.at(-1)})`);
});
