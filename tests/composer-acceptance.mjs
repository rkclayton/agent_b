// Item 36f: the message box holds Send alone; the microphone sits in the row under it, directly
// left of the agent indicator; a file is attached by dropping it on the page or pasting it into
// the message box. The real app with the stand-in model.
//   AGENTB_APP=<folder with Agent_b.exe> node --test tests/composer-acceptance.mjs
// AGENTB_COMPOSER_OUT=<folder> keeps the captures and measurements there.
import assert from "node:assert/strict";
import { mkdir, mkdtemp, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { after, before, test } from "node:test";
import { auditLayoutSnapshot, collectLayoutSnapshot } from "./layout-gate.mjs";
import { start } from "./ui-harness.mjs";

const app = resolve(process.env.AGENTB_APP || ".");
const out = process.env.AGENTB_COMPOSER_OUT ? resolve(process.env.AGENTB_COMPOSER_OUT) : "";
const longName = "Quarterly reconciliation assistant for the northern region accounts";
const png = Buffer.from("iVBORw0KGgoAAAANSUhEUgAAAAIAAAACCAYAAABytg0kAAAAFElEQVR4nGP4z8DAwMDAxMDAwMAAAAwAAf9RZ5JqAAAAAElFTkSuQmCC", "base64");
const evidence = {};
let harness, page, speechStops = 0, holdStream = null;

before(async () => {
  const temp = await mkdtemp(join(tmpdir(), "agentb-36f-"));
  harness = await start({ exe: join(app, "Agent_b.exe"), appRoot: resolve("."), data: join(temp, "data"), viewport: { width: 1280, height: 860 },
    configure: (config) => { config.agents[0].name = longName; } });
  // the host's recogniser, stood in: available offline, two partials then a final line
  await harness.context.route("**/api/speech", (route) => route.fulfill({ contentType: "application/json", body: JSON.stringify({ available: true, offline: true, reason: "" }) }));
  // a held stream stays open until the test lets it go, as a recogniser that is still listening
  await harness.context.route("**/api/speech/stream", async (route) => {
    if (holdStream) await holdStream.promise;
    return route.fulfill({ contentType: "text/event-stream", body: `data: ${JSON.stringify({ partial: "count the" })}\n\ndata: ${JSON.stringify({ final: "count the alerts" })}\n\ndata: ${JSON.stringify({ done: true })}\n\n` });
  });
  await harness.context.route("**/api/speech/stop", (route) => { speechStops++; return route.fulfill({ contentType: "application/json", body: "{}" }); });
  page = await harness.context.newPage();
  await page.goto(`${harness.base}/chat`, { waitUntil: "domcontentloaded" });
  await page.locator(".chat-folder-choices #chat-agent-choice").waitFor();
});

after(async () => {
  if (out) {
    await mkdir(out, { recursive: true });
    await writeFile(join(out, "36f-composer.json"), JSON.stringify(evidence, null, 2));
  }
  await harness?.stop();
});

const dropOn = (name, type, bytes) => page.evaluate(({ name, type, bytes }) => {
  const transfer = new DataTransfer();
  transfer.items.add(new File([new Uint8Array(bytes)], name, { type }));
  document.body.dispatchEvent(new DragEvent("drop", { bubbles: true, cancelable: true, dataTransfer: transfer }));
}, { name, type, bytes: [...bytes] });

const pasteInto = (name, type, bytes) => page.evaluate(({ name, type, bytes }) => {
  const transfer = new DataTransfer();
  transfer.items.add(new File([new Uint8Array(bytes)], name, { type }));
  document.getElementById("chat-task").dispatchEvent(new ClipboardEvent("paste", { bubbles: true, cancelable: true, clipboardData: transfer }));
}, { name, type, bytes: [...bytes] });

// the file shows in the attachment row, is sent with a message, and arrives in the transcript
async function attachedAndSent(name, deliver, label) {
  await deliver();
  await page.locator(".chat-pending-file .attachment-bubble-remove").first().waitFor({ timeout: 15000 });
  const pending = await page.locator("#chat-attachments").innerText();
  await page.locator("#chat-task").fill(`attachment ${label}`);
  await page.locator("#chat-task").press("Enter");
  await page.locator("#chat-log .chat-user").filter({ hasText: `attachment ${label}` }).locator(".attachment-bubble").first().waitFor({ timeout: 15000 });
  const sent = await page.locator("#chat-log .chat-user").filter({ hasText: `attachment ${label}` }).innerText();
  evidence[label] = { pending: pending.replace(/\s+/g, " ").trim(), sent: sent.replace(/\s+/g, " ").trim() };
  for (let tries = 0; tries < 100 && (await harness.getState()).sessions[Object.keys(harness.initial.sessions)[0]]?.run?.status !== "idle"; tries++) await new Promise((done) => setTimeout(done, 100));
  return evidence[label];
}

test("no attach button or attach menu is on the page 36f", async () => {
  const found = await page.evaluate(() => ({ attach: document.querySelectorAll("#chat-attach, #chat-attach-menu, #chat-attach-browse, #chat-attach-exchange, #chat-file-picker").length, actions: [...document.querySelectorAll(".chat-input-actions button")].map((node) => node.id) }));
  evidence.page = found;
  assert.equal(found.attach, 0);
  assert.deepEqual(found.actions, ["chat-send"]);
});

test("a text file dropped on the page is attached and sent 36f", async () => {
  const seen = await attachedAndSent("dropped-note.txt", () => dropOn("dropped-note.txt", "text/plain", Buffer.from("dropped note\n")), "text dropped");
  assert.match(seen.sent, /dropped-note\.txt/);
});

test("a picture dropped on the page is attached and sent 36f", async () => {
  const seen = await attachedAndSent("dropped-picture.png", () => dropOn("dropped-picture.png", "image/png", png), "picture dropped");
  assert.match(seen.sent, /dropped-picture\.png/);
});

test("a text file pasted into the message box is attached and sent 36f", async () => {
  const seen = await attachedAndSent("pasted-note.txt", () => pasteInto("pasted-note.txt", "text/plain", Buffer.from("pasted note\n")), "text pasted");
  assert.match(seen.sent, /pasted-note\.txt/);
});

test("a picture pasted into the message box is attached and sent 36f", async () => {
  // a pasted screenshot has no name; the chip calls it a pasted image
  const seen = await attachedAndSent("", () => pasteInto("", "image/png", png), "picture pasted");
  assert.match(seen.pending + seen.sent, /Pasted image|image/i);
});

test("the microphone sits directly left of the agent indicator at 1280, 900 and 640 wide 36f", async () => {
  for (const width of [1280, 900, 640]) {
    await page.setViewportSize({ width, height: 860 });
    await page.waitForTimeout(300);
    const geometry = await page.evaluate(() => {
      const row = document.querySelector(".chat-folder-choices"), mic = document.getElementById("chat-mic"), agent = document.getElementById("chat-agent-choice");
      const r = row.getBoundingClientRect(), m = mic.getBoundingClientRect(), a = agent.getBoundingClientRect();
      const visible = [...row.children].filter((node) => node.getClientRects().length && getComputedStyle(node).display !== "none");
      return { mic: [m.left, m.right, m.top, m.bottom], agent: [a.left, a.right, a.top, a.bottom], row: [r.left, r.right], nextToMic: visible[visible.indexOf(mic) + 1]?.id || "", gap: a.left - m.right, centers: (m.top + m.bottom) / 2 - (a.top + a.bottom) / 2, micWhole: mic.scrollWidth <= mic.clientWidth + 1, agentFits: a.right <= r.right + 0.5 && a.left >= m.right };
    });
    const snapshot = await page.evaluate(collectLayoutSnapshot, ".chat-composer");
    const failures = auditLayoutSnapshot(snapshot);
    evidence[`layout ${width}`] = { geometry, failures };
    if (out) await page.screenshot({ path: join(out, `36f-composer-${width}x860.png`) });
    assert.equal(geometry.nextToMic, "chat-agent-choice", `at ${width} the mic is followed by ${geometry.nextToMic}`);
    assert.ok(geometry.gap >= 0 && geometry.gap <= 8, `at ${width} the gap from mic to indicator is ${geometry.gap}`);
    assert.ok(Math.abs(geometry.centers) <= 1, `at ${width} the mic sits ${geometry.centers} px off the indicator's line`);
    assert.ok(geometry.mic[0] >= geometry.row[0] && geometry.mic[1] <= geometry.row[1], `at ${width} the mic is outside its row`);
    assert.ok(geometry.micWhole && geometry.agentFits, `at ${width} something is clipped: ${JSON.stringify(geometry)}`);
    // Send is drawn inside the message box's own padding (item 2ge), so that one pair overlaps by
    // design; a name longer than half the row is shortened with an ellipsis as before this item,
    // its whole name on hover — cut short by design, never covered or pushed out by the mic
    const title = await page.locator("#chat-agent-choice").getAttribute("title");
    const shortened = (failure) => failure.rule === "L1" && failure.element.includes(longName) && title.includes(longName);
    evidence[`layout ${width}`].agentTitle = title;
    assert.deepEqual(failures.filter((failure) => failure.element !== "Task / Send" && !shortened(failure)), [], `layout at ${width}: ${JSON.stringify(failures)}`);
  }
  await page.setViewportSize({ width: 1280, height: 860 });
});

test("dictation starts and stops from the microphone's new place 36f", async () => {
  const mic = page.locator(".chat-folder-choices > #chat-mic");
  // started by a click there: the words arrive in the message box and the recogniser ends
  await page.locator("#chat-task").fill("");
  await mic.click();
  await page.waitForFunction(() => document.getElementById("chat-task").value.includes("count the alerts"));
  await page.waitForFunction(() => document.getElementById("chat-mic").dataset.state === "idle");
  const heard = await page.locator("#chat-task").inputValue();
  // stopped by a second click while it is still listening
  let release;
  holdStream = { promise: new Promise((done) => { release = done; }) };
  const stopsBefore = speechStops;
  await mic.click();
  await page.waitForFunction(() => document.getElementById("chat-mic").dataset.state === "listening");
  const listeningTitle = await mic.getAttribute("title");
  await mic.click();
  await page.waitForFunction(() => document.getElementById("chat-mic").dataset.state === "idle");
  const stops = speechStops - stopsBefore;
  release(); holdStream = null;
  evidence.dictation = { heard, listeningTitle, stops, idleTitle: await mic.getAttribute("title") };
  assert.match(heard, /count the alerts/);
  assert.match(listeningTitle, /^Stop dictating · /);
  assert.match(evidence.dictation.idleTitle, /^Dictate · /);
  assert.ok(stops >= 1, "the second click stops the recogniser");
  await page.locator("#chat-task").fill("");
});

test("tab order runs message box, Send, microphone, agent indicator 36f", async () => {
  await page.locator("#chat-task").fill("draft");
  await page.locator("#chat-task").focus();
  const order = ["chat-task"];
  for (let step = 0; step < 6; step++) {
    await page.keyboard.press("Tab");
    order.push(await page.evaluate(() => document.activeElement?.id || document.activeElement?.className || document.activeElement?.tagName));
  }
  evidence.tab = order;
  const at = (id) => order.indexOf(id);
  assert.ok(at("chat-task") < at("chat-send") && at("chat-send") < at("chat-mic") && at("chat-mic") < at("chat-agent-choice"), JSON.stringify(order));
  assert.equal(at("chat-send"), 1, `Send follows the message box: ${JSON.stringify(order)}`);
  assert.equal(at("chat-agent-choice"), at("chat-mic") + 1, `the indicator follows the mic: ${JSON.stringify(order)}`);
  await page.locator("#chat-task").fill("");
});
