// Item 348 through normal dispatch in the packaged app: a 145-target batch
// read where 133 answer, 7 are refused and 5 stay rate limited. The model
// reads a PARTIAL coverage line first, the activity row says so, and both
// survive a reload.
import { expect, test } from "@playwright/test";
import { execFile } from "node:child_process";
import { mkdtemp } from "node:fs/promises";
import { createServer } from "node:http";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";

import { start } from "../ui-harness.mjs";

const run = promisify(execFile);
const repo = resolve(fileURLToPath(new URL("../..", import.meta.url)));

test("a batch read reports partial coverage from its responses", async ({}, testInfo) => {
  test.setTimeout(180_000);
  const root = await mkdtemp(join(tmpdir(), "agentb-348-"));
  const exe = join(root, "Agent_b.exe");
  await run(join(repo, ".tools", "go", "bin", "go.exe"), ["build", "-o", exe, "./cmd/harness"], { cwd: repo, windowsHide: true });
  const hits = new Map();
  const service = createServer((request, response) => {
    const id = Number(request.url.split("/").pop());
    hits.set(id, (hits.get(id) || 0) + 1);
    if (id > 140) { response.writeHead(429, { "Retry-After": "0" }); return response.end(); }
    if (id > 133) { response.writeHead(403); return response.end(); }
    response.writeHead(200, { "Content-Type": "application/json" });
    response.end(JSON.stringify(id % 10 === 0 ? [] : { id, name: `record ${id}` }));
  });
  await new Promise((done) => service.listen(0, "127.0.0.1", done));
  const harness = await start({ exe, appRoot: repo, data: join(root, "data"), configure: (config) => {
    config.services = { tickets: { kind: "http", base_url: `http://127.0.0.1:${service.address().port}`, auth: "none", allowed_methods: ["GET"], timeout_s: 5, max_body_kb: 64 } };
  } });
  try {
    const page = await harness.context.newPage();
    await page.setViewportSize({ width: 1280, height: 860 });
    await page.goto(`${harness.base}/chat?setup=skip`);
    await page.locator("#chat-task").fill("batch read fixture");
    await page.locator("#chat-task").press("Enter");
    await expect(page.getByText(/batch answer — PARTIAL: 133 of 145 distinct targets fully read/)).toBeVisible({ timeout: 60_000 });
    expect(hits.get(7)).toBe(1);
    expect(hits.get(137)).toBe(1);
    expect(hits.get(141)).toBe(5);

    // what the model was given: the receipt, coverage first
    const answerRequest = harness.modelRequests.find((request) => (request.messages || []).some((message) => message.role === "tool" && String(message.content).includes("coverage")));
    const toolMessage = String(answerRequest.messages.findLast((message) => message.role === "tool").content);
    console.log(`model-visible start: ${toolMessage.slice(0, 160)}`);
    expect(toolMessage).toContain('"coverage":"PARTIAL: 133 of 145 distinct targets fully read; 7 failed; 5 not read; resume with reads.resume receipt-');
    expect(toolMessage).toContain('"duplicates":2');

    const fold = page.getByRole("button", { name: /Worked/ }).first();
    if (await fold.getAttribute("aria-expanded") !== "true") await fold.click();
    await expect(page.getByRole("button", { name: /Read 133 of 145 · tickets · partial/ })).toBeVisible();
    await page.screenshot({ path: testInfo.outputPath("batch-reads-1280.png") });
    await page.reload();
    const reopened = page.getByRole("button", { name: /Worked/ }).first();
    await expect(reopened).toBeVisible({ timeout: 15_000 });
    if (await reopened.getAttribute("aria-expanded") !== "true") await reopened.click();
    await expect(page.getByRole("button", { name: /Read 133 of 145 · tickets · partial/ })).toBeVisible();
  } finally {
    await harness.stop();
    service.close();
  }
});
