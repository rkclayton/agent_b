// Item 347 in the packaged app: the parent sends a helper with one read-only
// service; the helper's actual tool list, the request that reached the
// service, its answer and the green activity row are checked live and after a
// reload.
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

test("a helper reads one service through its read-only grant", async ({}, testInfo) => {
  test.setTimeout(180_000);
  const root = await mkdtemp(join(tmpdir(), "agentb-347-"));
  const exe = join(root, "Agent_b.exe");
  await run(join(repo, ".tools", "go", "bin", "go.exe"), ["build", "-o", exe, "./cmd/harness"], { cwd: repo, windowsHide: true });
  const requests = [];
  const service = createServer((request, response) => {
    requests.push(`${request.method} ${request.url}`);
    response.writeHead(200, { "Content-Type": "application/json" });
    response.end(JSON.stringify({ items: ["first note"] }));
  });
  await new Promise((done) => service.listen(0, "127.0.0.1", done));
  const harness = await start({ exe, appRoot: repo, data: join(root, "data"), configure: (config) => {
    config.services = { notes: { kind: "http", base_url: `http://127.0.0.1:${service.address().port}`, auth: "none", allowed_methods: ["GET", "POST"], timeout_s: 5, max_body_kb: 64 } };
  } });
  try {
    const page = await harness.context.newPage();
    await page.setViewportSize({ width: 1280, height: 860 });
    await page.goto(`${harness.base}/chat?setup=skip`);
    await page.locator("#chat-task").fill("helper service fixture");
    await page.locator("#chat-task").press("Enter");
    await expect(page.getByText("the helper finished")).toBeVisible({ timeout: 30_000 });
    await page.getByRole("button", { name: /delegated a task/ }).click();
    const row = page.getByRole("button", { name: /Helper · notes · read-only/ });
    await expect(row).toBeVisible();
    expect(requests).toEqual(["GET /items"]);

    // the helper's own request: its actual tools, and call_service scoped to notes
    const helperRequest = harness.modelRequests.find((request) => JSON.stringify(request.messages || []).includes("list the notes via the service") && !JSON.stringify(request.messages || []).includes("helper service fixture"));
    const tools = (helperRequest?.tools || []).map((tool) => tool.function?.name);
    console.log(`helper tools: ${tools.join(", ")}`);
    expect(tools).toContain("call_service");
    expect(tools).not.toContain("delegate");
    const callService = helperRequest.tools.find((tool) => tool.function?.name === "call_service");
    expect(callService.function.description).toContain("Read notes with GET or HEAD");
    expect(JSON.stringify(callService)).not.toContain("connector");
    const answered = harness.modelRequests.some((request) => JSON.stringify(request.messages || []).includes("first note"));
    expect(answered).toBe(true);
    await page.screenshot({ path: testInfo.outputPath("helper-grant-live-1280.png") });

    await page.reload();
    const fold = page.getByRole("button", { name: /delegated a task/ });
    await expect(fold).toBeVisible({ timeout: 15_000 });
    if (await fold.getAttribute("aria-expanded") !== "true") await fold.click();
    await expect(page.getByRole("button", { name: /Helper · notes · read-only/ })).toBeVisible();
    await page.screenshot({ path: testInfo.outputPath("helper-grant-reopened-1280.png") });
  } finally {
    await harness.stop();
    service.close();
  }
});
