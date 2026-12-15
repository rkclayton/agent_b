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
