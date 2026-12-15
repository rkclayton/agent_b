// Item 38d: feedback is one small panel with one Send. The real app with the stand-in model and a
// stand-in feedback receiver on loopback; each test drives the panel from a thumb on an answer.
//   AGENTB_APP=<folder with Agent_b.exe> node --test tests/feedback-acceptance.mjs
// AGENTB_FEEDBACK_OUT=<folder> writes the panel's capture there.
import assert from "node:assert/strict";
import { createServer } from "node:http";
import { mkdir, mkdtemp } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { after, before, test } from "node:test";
import { sleep, start } from "./ui-harness.mjs";

const app = resolve(process.env.AGENTB_APP || ".");
const out = process.env.AGENTB_FEEDBACK_OUT ? resolve(process.env.AGENTB_FEEDBACK_OUT) : "";
const deliveries = [];
let harness, page, receiver;

const panel = () => page.locator(".feedback-dialog");
const lastThumb = (value) => page.locator(`.chat-response-actions .chat-response-action.${value}`).last();

async function answer(text) {
  const before = await page.locator(".chat-response-actions").count();
  await page.locator("#chat-composer textarea").fill(text);
  await page.keyboard.press("Enter");
  await page.waitForFunction((count) => document.querySelectorAll(".chat-response-actions").length > count, before, { timeout: 30000 });
}

before(async () => {
  receiver = createServer(async (request, response) => {
    const chunks = [];
    for await (const chunk of request) chunks.push(chunk);
    deliveries.push({ path: request.url, body: JSON.parse(Buffer.concat(chunks).toString()) });
    response.writeHead(201, { "Content-Type": "application/json" });
    response.end(JSON.stringify({ accepted: true, ...(request.url.endsWith("/content") && { receipt: "fixture_receipt_0123456789abcdefghij", expires_at: "2030-01-01T00:00:00Z" }) }));
  });
  await new Promise((done) => receiver.listen(0, "127.0.0.1", done));
  process.env.AGENTB_FEEDBACK_FIXTURE_URL = `http://127.0.0.1:${receiver.address().port}`;
  const temp = await mkdtemp(join(tmpdir(), "agentb-38d-"));
  harness = await start({ exe: join(app, "Agent_b.exe"), appRoot: resolve("."), data: join(temp, "data"), viewport: { width: 1280, height: 860 } });
  page = await harness.context.newPage();
  await page.goto(`${harness.base}/chat`, { waitUntil: "domcontentloaded" });
  await page.locator("#chat-composer").waitFor({ state: "attached" });
});

after(async () => {
  await harness?.stop();
  receiver?.close();
});

test("a thumb alone and Send delivers the rating, and the thumb stays lit 38d", async () => {
  await answer("first answer to rate");
  await lastThumb("positive").click();
  await panel().waitFor();
  assert.equal(await panel().getByRole("button", { name: "Good" }).getAttribute("aria-pressed"), "true", "the clicked thumb is chosen");
  assert.equal(await panel().locator("input[type=checkbox]").isChecked(), false, "the answer is not included unless ticked");
  if (out) {
    await mkdir(out, { recursive: true });
    await page.screenshot({ path: join(out, "38d-panel-1280x860.png") });
  }
  const sent = deliveries.length;
  await panel().getByRole("button", { name: "Send" }).click();
  await panel().waitFor({ state: "detached" });
  const fresh = deliveries.slice(sent);
  assert.deepEqual(fresh.map((delivery) => delivery.path), ["/v1/feedback/rating"]);
  assert.equal(fresh[0].body.rating, "positive");
  assert.equal(await lastThumb("positive").getAttribute("aria-pressed"), "true", "the thumb on the end line stays lit");
});

test("a thumb, both boxes and the answer go in one Send 38d", async () => {
  await answer("second answer to rate");
  await lastThumb("negative").click();
  await panel().waitFor();
  await panel().getByLabel("What worked?").fill("it found the file");
  await panel().getByLabel("What didn't?").fill("it took too long");
  await panel().getByLabel("Include this answer").check();
  const sent = deliveries.length;
  await panel().getByRole("button", { name: "Send" }).click();
  await panel().waitFor({ state: "detached" });
  const fresh = deliveries.slice(sent);
  assert.deepEqual(fresh.map((delivery) => delivery.path), ["/v1/feedback/rating", "/v1/feedback/content"]);
  assert.equal(fresh[0].body.rating, "negative");
  assert.match(fresh[1].body.comment, /What worked: it found the file/);
  assert.match(fresh[1].body.comment, /What didn't: it took too long/);
  assert.ok(fresh[1].body.excerpt_opt_in && fresh[1].body.excerpt.length > 0, "the answer as shown is attached");
});

test("text holding a key is refused on one line, kept, and nothing is sent until it is fixed 38d", async () => {
  await answer("third answer to rate");
  await lastThumb("negative").click();
  await panel().waitFor();
  const key = "sk-" + "standin".repeat(4);
  const box = panel().getByLabel("What didn't?");
  await box.fill(`it pasted my key ${key}`);
  const sent = deliveries.length;
  await panel().getByRole("button", { name: "Send" }).click();
  const line = panel().locator(".feedback-status");
  await line.waitFor({ state: "visible" });
  assert.match(await line.textContent(), /passwords or keys/);
  assert.ok(await line.evaluate((node) => { const probe = document.createElement("span"); probe.style.color = "var(--alarm)"; node.append(probe); const red = getComputedStyle(probe).color === getComputedStyle(node).color; probe.remove(); return red; }), "the line is in the alarm colour");
  assert.equal(await box.inputValue(), `it pasted my key ${key}`, "his text is kept");
  assert.equal(deliveries.length, sent, "nothing was sent");
  await box.fill("it pasted my key, now taken out");
  await panel().getByRole("button", { name: "Send" }).click();
  await panel().waitFor({ state: "detached" });
  assert.deepEqual(deliveries.slice(sent).map((delivery) => delivery.path), ["/v1/feedback/rating", "/v1/feedback/content"]);
});

test("closing the panel or leaving the chat sends nothing 38d", async () => {
  await answer("fourth answer to rate");
  const sent = deliveries.length;
  await lastThumb("positive").click();
  await panel().waitFor();
  await panel().getByLabel("What worked?").fill("written, then closed");
  await panel().getByRole("button", { name: "Close" }).click();
  await panel().waitFor({ state: "detached" });
  await lastThumb("positive").click();
  await panel().waitFor();
  await panel().getByLabel("What worked?").fill("written, then the chat was left");
  await page.goto(`${harness.base}/chat`, { waitUntil: "domcontentloaded" }); // he leaves the chat
  await page.locator("#chat-composer").waitFor({ state: "attached" });
  assert.equal(await panel().count(), 0);
  await sleep(500);
  assert.equal(deliveries.length, sent, "nothing was sent");
});

// Item 388: one end line under each finished turn: how it ended, the run's time, when, and the
// answer's controls; hidden until the pointer or focus is in the turn, taking its space throughout.
const lastTurn = () => page.locator(".chat-response").last();
const endLine = () => lastTurn().locator(".chat-turn-end");
async function sendAndEnd(text, { stop = false } = {}) {
  const before = await page.locator(".chat-turn-end").count();
  await page.locator("#chat-composer textarea").fill(text);
  await page.keyboard.press("Enter");
  if (stop) {
    await page.locator('#chat-send[data-mode="stop"]').waitFor({ timeout: 15000 });
    await sleep(1500);
    assert.equal(await page.locator(".chat-turn-end").count(), before, "no end line while the run works");
    await page.locator("#chat-send").click();
  }
  await page.waitForFunction((count) => document.querySelectorAll(".chat-turn-end").length > count, before, { timeout: 60000 });
  await page.mouse.move(2, 2);
  await sleep(300);
}
const ending = () => endLine().evaluate((line) => ({
  text: [...line.children].filter((node) => !node.matches(".chat-response-actions")).map((node) => node.textContent).join(" "),
  title: line.querySelector("time")?.title || "", opacity: getComputedStyle(line).opacity,
  buttons: [...line.querySelectorAll(".chat-response-action")].map((button) => button.getAttribute("aria-label")),
  height: line.closest(".chat-response").getBoundingClientRect().height,
}));

test("a finished turn ends with one line, shown on hover and focus, moving nothing (388 checks 1-3)", async () => {
  await sendAndEnd("hello again");
  const hidden = await ending();
  assert.equal(hidden.opacity, "0", "hidden while the pointer is elsewhere");
  assert.match(hidden.text, /^Done · \d+s · \d{1,2}:\d{2}( [AP]M)?$/, hidden.text);
  assert.ok(hidden.title.length > hidden.text.split(" · ").at(-1).length, "the full date and time on hover");
  assert.equal(hidden.buttons.length, 4, "copy, read aloud and both ratings");
  assert.deepEqual([hidden.buttons[0], ...hidden.buttons.slice(2)], ["Copy response", "Rate response thumbs up", "Rate response thumbs down"]);
  assert.equal(await lastTurn().locator(".chat-finished-answer .chat-response-actions").count(), 0, "nothing to the right of the answer");
  assert.doesNotMatch(await lastTurn().innerText(), /Worked \d/, "no Worked <n> s");
  await lastTurn().hover();
  const shown = await ending();
  assert.equal(shown.opacity, "1", "shown with the pointer over the turn");
  assert.equal(shown.height, hidden.height, "showing it moves nothing");
  await page.mouse.move(2, 2);
  await endLine().locator(".chat-response-action").first().focus();
  assert.equal((await ending()).opacity, "1", "shown while keyboard focus is in it");
});

test("stopped by him and ended by the server each say so; reopened, every line is the same (388 checks 1 and 3)", async () => {
  await sendAndEnd("load fixture 30 0", { stop: true });
  const stopped = await ending();
  assert.match(stopped.text, /^Stopped by you · \d+s · /, stopped.text);
  assert.ok(!stopped.buttons.includes("Copy response") && !stopped.buttons.includes("Speak response"), "no copy or read aloud without answer text");
  await sendAndEnd("server error fixture");
  const failed = await ending();
  assert.match(failed.text, /^Ended: the model server returned an error · \d+s · /, failed.text);
  const before = await page.locator(".chat-turn-end").evaluateAll((lines) => lines.map((line) => line.textContent));
  await page.reload({ waitUntil: "domcontentloaded" });
  await page.waitForFunction((count) => document.querySelectorAll(".chat-turn-end").length === count, before.length, { timeout: 15000 });
  assert.deepEqual(await page.locator(".chat-turn-end").evaluateAll((lines) => lines.map((line) => line.textContent)), before, "the same lines after reopening");
  if (out) {
    try {
      for (const [name, width] of [["1280", 1280], ["narrow", 304]]) {
        await page.setViewportSize({ width, height: 860 });
        if (width < 400) {
          await page.evaluate(() => localStorage.setItem("agentb.chat-list", JSON.stringify({ width: 240, hidden: true })));
          await page.reload({ waitUntil: "domcontentloaded" });
          await page.locator(".chat-turn-end").nth(before.length - 1).waitFor({ state: "attached" });
        }
        await sleep(400);
        for (const [kind, turn] of [["done", page.locator(".chat-response").filter({ hasText: "ui harness reply" }).last()], ["stopped", page.locator(".chat-response").nth(before.length - 2)], ["ended", lastTurn()]]) {
          await turn.scrollIntoViewIfNeeded();
          await turn.hover();
          await turn.screenshot({ path: join(out, `388-end-line-${kind}-${name}.png`) });
        }
      }
    } finally {
      await page.setViewportSize({ width: 1280, height: 860 });
      await page.evaluate(() => localStorage.removeItem("agentb.chat-list"));
    }
  }
});

test("undo is the last row of the opened files list, with its confirmation and result (388 check 4)", async () => {
  await sendAndEnd("acceptance: undo-files alpha");
  const turn = lastTurn();
  assert.equal(await turn.getByRole("button", { name: "Undo file changes" }).count(), 0, "not on the turn head");
  await turn.getByRole("button", { name: /files? changed/ }).click();
  const last = turn.locator(".chat-file-list > :last-child");
  await last.waitFor();
  assert.equal(await last.textContent(), "↶ Undo these changes");
  if (out) await turn.screenshot({ path: join(out, "388-undo-row.png") });
  await last.click();
  await page.locator(".confirm-popover").getByRole("button", { name: "Undo", exact: true }).click();
  await turn.locator(".chat-work-undo-result").waitFor({ state: "visible" });
  assert.match(await turn.locator(".chat-work-undo-result").textContent(), /restored undo-alpha-one\.txt/);
});
