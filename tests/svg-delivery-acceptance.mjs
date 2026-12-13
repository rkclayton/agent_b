import assert from "node:assert/strict";
import { once } from "node:events";
import { mkdir, mkdtemp, readFile, writeFile } from "node:fs/promises";
import { createServer } from "node:http";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { removeTreeWithinAllowedRoots } from "../tools/removal-guard.mjs";
import { imagePixels, start, waitFor } from "./ui-harness.mjs";

const exe = resolve(process.argv[2] || "dist/Agent_b.exe");
const evidence = resolve(process.argv[3] || "logs/evidence/svg-delivery");
await mkdir(evidence, { recursive: true });
const root = await mkdtemp(join(tmpdir(), "agentb-svg-"));
const name = "Overview café.svg";
const invalidName = "Unreadable.svg";
const draw = "Deliver the fixture overview as an SVG file.";
const invalid = "Deliver an unreadable drawing fixture.";
const code = "Show the SVG markup as an example.";
const codeExample = '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"></svg>';
let unexpectedRequests = 0;
const requests = [];
let drawing;
const model = createServer(async (req, res) => {
  if (req.url === "/canary") {
    unexpectedRequests++;
    res.end();
    return;
  }
  if (req.url.endsWith("/models")) {
    res.setHeader("Content-Type", "application/json");
    res.end(JSON.stringify({ data: [{ id: "ui-harness" }] }));
    return;
  }
  if (!req.url.endsWith("/chat/completions")) { res.writeHead(404).end(); return; }
  let raw = "";
  for await (const chunk of req) raw += chunk;
  const body = JSON.parse(raw);
  if (!body.stream) {
    res.setHeader("Content-Type", "application/json");
    res.end(JSON.stringify({ choices: [{ message: { content: "Fixture title" }, finish_reason: "stop" }] }));
    return;
  }
  requests.push(body);
  const last = body.messages.findLastIndex(message => message.role === "user");
  const question = body.messages[last]?.content;
  const written = body.messages.slice(last + 1).some(message => message.role === "tool");
  let delta = { content: "Fixture answer. " + question };
  if (!written && (question === draw || question === invalid)) {
    const args = question === draw ? { path: name, content: drawing } : { path: invalidName, content: "Invalid SVG fixture." };
    delta = { tool_calls: [{ index: 0, id: question === draw ? "draw-overview" : "draw-invalid", type: "function", function: {
      name: "write_file", arguments: JSON.stringify(args),
    } }] };
  }
  if (written && (question === draw || question === invalid)) {
    delta.content += "\n\n[Delivered SVG](" + encodeURIComponent(question === draw ? name : invalidName) + ")";
  }
  if (question === code) delta.content += "\n\n```svg\n" + codeExample + "\n```";
  res.setHeader("Content-Type", "text/event-stream");
  res.end("data: " + JSON.stringify({ choices: [{ delta, finish_reason: delta.tool_calls ? "tool_calls" : "stop" }] }) + "\n\ndata: [DONE]\n\n");
});
model.listen(0, "127.0.0.1");
await once(model, "listening");
const url = "http://127.0.0.1:" + model.address().port;
drawing = `<svg xmlns="http://www.w3.org/2000/svg" width="480" height="180" viewBox="0 0 480 180">
  <rect width="480" height="180" rx="16" fill="#172237"/>
  <path d="M32 138 L120 92 L212 116 L308 52 L446 34" fill="none" stroke="#69e1b7" stroke-width="7"/>
  <text x="32" y="42" fill="#e5edf9" font-size="24">Fixture overview</text>
  <script>fetch("${url}/canary")</script>
  <image href="${url}/canary" width="10" height="10"/>
</svg>
`;

let harness, page;
const launch = async reuseConfig => {
  harness = await start({
    exe, appRoot: resolve("."), data: join(root, "app"), isolatedBrowser: true, reachable: false, reuseConfig,
    configure: cfg => { cfg.connections[0].base_url = url; cfg.deliver.mode = "chips"; },
  });
  page = await harness.context.newPage();
  page.setDefaultTimeout(15000);
};
const reply = question => page.getByText("Fixture answer. " + question, { exact: true })
  .locator("xpath=ancestor::section[contains(@class,'chat-response')][1]");
const send = async question => {
  await page.locator("#chat-task").fill(question);
  await page.locator("#chat-send").click();
  await reply(question).waitFor();
  await waitFor(() => page.locator("#chat-send").evaluate(node => node.dataset.mode === "send"), "run completion");
};
const download = async (card, filename, contents) => {
  const location = page.url();
  const response = page.waitForEvent("download");
  await card.getByRole("link", { name: "Download SVG" }).press("Enter");
  const artifact = await response;
  assert.equal(artifact.suggestedFilename(), filename);
  const target = join(root, "download.svg");
  await artifact.saveAs(target);
  assert.deepEqual(await readFile(target), Buffer.from(contents, "utf8"));
  assert.equal(page.url(), location);
};
const hasImage = node => node.complete && node.naturalWidth === 480 && node.naturalHeight === 180;

try {
  await launch(false);
  const [id] = Object.keys(harness.initial.sessions);
  const go = chat => page.goto(harness.base + "/chat?setup=skip&session=" + encodeURIComponent(chat));
  await go(id);
  const headers = { "X-AgentB-Mutation-Token": harness.mutationToken };
  const toggle = await page.request.post(harness.base + "/api/tools/visualization", { headers, data: { session_id: id, enabled: false } });
  assert.equal(toggle.status(), 200);
  assert.equal((await toggle.json()).effective_enabled, false);
  const previewResult = page.waitForResponse(response => response.url().includes("/api/delivered-svg?") && response.url().includes("preview=1"));
  await send(draw);
  const card = reply(draw).locator(".chat-delivered-file");
  const preview = card.getByRole("img", { name });
  await preview.scrollIntoViewIfNeeded();
  await waitFor(() => preview.evaluate(hasImage), "delivered image decode");
  const previewResponse = await previewResult;
  assert.equal(previewResponse.status(), 200);
  assert.equal(previewResponse.headers()["content-type"], "image/svg+xml");
  assert.match(previewResponse.headers()["content-security-policy"], /sandbox; default-src 'none'/);
  assert.equal(await previewResponse.request().headerValue("sec-fetch-dest"), "image");
  assert.ok(requests[0].tools.some(tool => tool.function.name === "write_file"));
  assert.ok(!requests[0].tools.some(tool => tool.function.name === "visualization"));
  await download(card, name, drawing);
  const expand = card.getByRole("button", { name: "View full size" });
  await expand.focus();
  await expand.click();
  const expanded = page.getByRole("dialog", { name }).getByRole("img", { name });
  await waitFor(() => expanded.evaluate(hasImage), "full-size SVG decode");
  await page.mouse.move(5, 5);
  await page.evaluate(() => document.body.classList.add("run-active"));
  for (const backing of ["#0d1014", "#eeeeee"]) {
    await page.evaluate(value => document.documentElement.style.setProperty("--bezel", value), backing);
    const textured = await imagePixels(page, expanded);
    await page.evaluate(() => {
      document.documentElement.style.setProperty("--etch-fade", "0");
      document.querySelector(".etch-current").style.opacity = "0";
    });
    assert.deepEqual(await imagePixels(page, expanded), textured);
    await page.evaluate(() => {
      document.documentElement.style.removeProperty("--etch-fade");
      document.querySelector(".etch-current").style.removeProperty("opacity");
    });
  }
  await page.evaluate(() => {
    document.documentElement.style.removeProperty("--bezel");
    document.body.classList.remove("run-active");
  });
  await page.getByRole("dialog", { name }).getByRole("button", { name: "Close" }).click();
  const reference = new URL(await card.getByRole("link", { name: "Download SVG" }).getAttribute("href"), harness.base);
  const direct = new URL(previewResponse.url());
  assert.equal((await page.request.get(direct.href)).status(), 404);
  assert.equal((await fetch(reference)).status, 401);
  const other = await page.request.post(harness.base + "/api/sessions", { headers, data: { label: "Separate SVG chat" } });
  assert.equal(other.status(), 201);
  const otherChat = (await other.json()).session;
  await writeFile(join(otherChat.workspace_dir, name), drawing);
  const foreign = new URL(reference);
  foreign.searchParams.set("session", otherChat.id);
  assert.equal((await page.request.get(foreign.href)).status(), 404);
  const substituted = new URL(reference);
  substituted.searchParams.set("path", invalidName);
  await send(invalid);
  const fallback = reply(invalid).locator(".chat-delivered-file");
  await fallback.getByText(/Preview unavailable/).waitFor();
  assert.equal(await fallback.locator("img").count(), 0);
  await download(fallback, invalidName, "Invalid SVG fixture.");
  assert.equal((await page.request.get(substituted.href)).status(), 404);
  await send(code);
  assert.equal((await reply(code).locator('.code-block[data-language="svg"] pre').textContent()).trim(), codeExample);
  assert.equal(await reply(code).locator(".chat-delivered-file").count(), 0);

  await harness.stop();
  await launch(true);
  await go(id);
  const reopened = reply(draw).locator(".chat-delivered-file");
  await reopened.waitFor();
  const reopenedReference = new URL(reference.pathname + reference.search, harness.base);
  assert.equal((await page.request.get(reopenedReference.href)).status(), 200, await reopened.innerText());
  for (const [width, height] of [[304, 254], [1280, 860], [1920, 1080]]) {
    await page.setViewportSize({ width, height });
    if (width === 304 && await page.locator("body.chat-list-visible").count()) {
      await page.getByRole("separator", { name: "Collapse chats" }).press("Enter");
    }
    const image = reopened.getByRole("img", { name });
    try {
      await image.scrollIntoViewIfNeeded();
    } catch (error) {
      await page.screenshot({ path: join(evidence, `svg-reopen-failed-${width}.png`) });
      throw new Error(`Reopened SVG card: ${await reopened.innerText()}`, { cause: error });
    }
    await waitFor(() => image.evaluate(hasImage), "reopened image decode");
    const bounds = await image.boundingBox();
    assert.ok(Math.abs(bounds.width - bounds.height * 480 / 180) < 2);
    assert.ok(bounds.x >= 0 && bounds.x + bounds.width <= width);
    assert.equal(await reopened.evaluate(node => node.scrollWidth <= node.clientWidth + 1), true);
    if (width === 304) {
      await download(reopened, name, drawing);
      await page.screenshot({ path: join(evidence, "svg-304-viewport.png") });
      await page.setViewportSize({ width, height: 560 });
    }
    await reopened.screenshot({ path: join(evidence, `svg-${width}.png`) });
  }
  await download(reopened, name, drawing);
  await page.evaluate(() => { document.documentElement.style.zoom = "1.25"; });
  await reopened.getByRole("img", { name }).scrollIntoViewIfNeeded();
  assert.equal(await reopened.evaluate(node => node.scrollWidth <= node.clientWidth + 1), true);
  await page.screenshot({ path: join(evidence, "svg-reopened-zoom.png") });
  await page.evaluate(() => { document.documentElement.style.zoom = ""; });
  const changedRoot = join(root, "other-folder");
  await mkdir(changedRoot);
  await writeFile(join(changedRoot, name), drawing);
  const afterHeaders = { "X-AgentB-Mutation-Token": harness.mutationToken };
  assert.equal((await page.request.post(harness.base + "/api/repositories", { headers: afterHeaders, data: { path: changedRoot } })).status(), 200);
  assert.equal((await page.request.post(harness.base + "/api/sessions/" + id + "/folder", { headers: afterHeaders, data: { path: changedRoot } })).status(), 200);
  assert.equal((await page.request.get(reopenedReference.href)).status(), 404);
  assert.equal(unexpectedRequests, 0);
  console.log("SVG live and reopened preview, three widths, byte-for-byte download, fallback, code block, and chat isolation passed.");
} finally {
  await harness?.stop();
  model.closeAllConnections();
  model.close();
  removeTreeWithinAllowedRoots(root, [tmpdir()], "SVG delivery fixture");
}
