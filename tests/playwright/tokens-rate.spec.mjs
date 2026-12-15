// Item 34x: while the model answers, the run's head shows the answer's tokens per
// second where a growing count showed; settled, its total tokens beside the time
// it took; the Activity averages card carries tokens per second measured only
// over generating time. One real stand-in response, captured at the three sizes.
import { expect, test } from "@playwright/test";
import { execFile } from "node:child_process";
import { mkdir, mkdtemp } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";

import { start } from "../ui-harness.mjs";
import { auditLayoutSnapshot, collectLayoutSnapshot } from "../layout-gate.mjs";

const run = promisify(execFile);
const repo = resolve(fileURLToPath(new URL("../..", import.meta.url)));
const sizes = [[1280, 860], [900, 760], [390, 844]];

test("the head shows the rate while answering, the total when settled, and Activity the generating rate", async ({}, testInfo) => {
  test.setTimeout(180_000);
  const root = await mkdtemp(join(tmpdir(), "agentb-34x-"));
  const exe = join(root, "Agent_b.exe");
  await run(join(repo, ".tools", "go", "bin", "go.exe"), ["build", "-o", exe, "./cmd/harness"], { cwd: repo, windowsHide: true });
  const harness = await start({ exe, appRoot: repo, data: join(root, "data"), streamDelayMs: 900 });
  const evidence = testInfo.outputPath("captures");
  await mkdir(evidence, { recursive: true });
  try {
    const page = await harness.context.newPage();
    await page.setViewportSize({ width: sizes[0][0], height: sizes[0][1] });
    await page.goto(`${harness.base}/chat?setup=skip`);
    await page.locator("#chat-task").fill("Say something.");
    await page.locator("#chat-task").press("Enter");
    const head = page.locator(".chat-work-status").last();
    // answering: the average rate, never a growing count
    await expect(head).toHaveText(/^writing · ~\d+ tok\/s/, { timeout: 20_000 });
    await expect(head).not.toHaveText(/\d+ tokens/);
    await page.screenshot({ path: join(evidence, "answering-1280.png") });
    // settled: the time it took and the tokens the model wrote
    await expect(page.locator(".chat-turn-end")).toHaveCount(1, { timeout: 30_000 });
    const totals = page.locator(".chat-work-summary-toggle").last();
    await expect(totals).toContainText("· 3 tokens");
    await page.reload();
    await expect(page.locator(".chat-work-summary-toggle").last()).toContainText("· 3 tokens");
    for (const [width, height] of sizes) {
      await page.setViewportSize({ width, height });
      await page.screenshot({ path: join(evidence, `settled-${width}.png`) });
    }
    // Activity: tokens per second over generating time, with the run count
    await page.setViewportSize({ width: sizes[0][0], height: sizes[0][1] });
    await page.getByRole("button", { name: "File", exact: true }).click();
    await page.getByRole("menuitem", { name: "Settings…", exact: true }).click();
    await page.locator('.settings-nav [data-id="activity"]').click();
    const row = page.locator("#settings-page").getByText("tokens / s", { exact: true });
    await expect(row).toBeVisible({ timeout: 10_000 });
    await expect(page.locator("#settings-page")).toContainText(/\d+\.\d · 1 run/);
    for (const [width, height] of sizes) {
      await page.setViewportSize({ width, height });
      await row.scrollIntoViewIfNeeded();
      await page.screenshot({ path: join(evidence, `activity-${width}.png`) });
      expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, ".settings-content"))).toEqual([]);
    }
  } finally {
    await harness.stop();
  }
});
