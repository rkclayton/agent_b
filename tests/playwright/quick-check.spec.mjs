// Item 34g: the experimental quick check's switch and tooltip in Settings.
import { expect, test } from "@playwright/test";
import { execFile } from "node:child_process";
import { mkdtemp } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";

import { start } from "../ui-harness.mjs";

const run = promisify(execFile);
const repo = resolve(fileURLToPath(new URL("../..", import.meta.url)));
const tip = "Makes one extra model call before each approval prompt that follows untrusted content, to check the command against what you asked for. Fewer prompts while on; more load on the model.";

test("the quick check ships off and its tooltip opens on focus, whole", async ({}, testInfo) => {
  test.setTimeout(120_000);
  const root = await mkdtemp(join(tmpdir(), "agentb-34g-"));
  const exe = join(root, "Agent_b.exe");
  await run(join(repo, ".tools", "go", "bin", "go.exe"), ["build", "-o", exe, "./cmd/harness"], { cwd: repo, windowsHide: true });
  const harness = await start({ exe, appRoot: repo, data: join(root, "data") });
  try {
    const page = await harness.context.newPage();
    for (const [name, width, height] of [["wide", 1920, 1080], ["standard", 1280, 860], ["smallest", 304, 254]]) {
      await page.setViewportSize({ width, height });
      await page.goto(`${harness.base}/chat?setup=skip#settings/advanced`);
      const toggle = page.getByRole("switch", { name: "Quick check before confirmations" });
      await expect(toggle).toHaveAttribute("aria-checked", "false");
      const mark = page.locator("#quick-check-tip");
      await mark.focus();
      await page.waitForTimeout(100);
      const shown = await mark.evaluate((node) => {
        const style = getComputedStyle(node, "::after");
        // the tip's place in the window, as placed (a pseudo-element has no rect)
        const left = Number(node.dataset.tipLeft), top = Number(node.dataset.tipTop);
        return { content: style.content, position: style.position, left, right: left + parseFloat(style.width), top, bottom: top + parseFloat(style.height) };
      });
      expect(shown.content).toContain("Fewer prompts while on; more load on the model.");
      expect(shown.position).toBe("fixed");
      // whole, inside the window
      expect(shown.left).toBeGreaterThanOrEqual(0);
      expect(shown.right).toBeLessThanOrEqual(width);
      expect(shown.top).toBeGreaterThanOrEqual(0);
      expect(shown.bottom).toBeLessThanOrEqual(height);
      await page.screenshot({ path: testInfo.outputPath(`quick-check-${name}.png`) });
    }
    await page.setViewportSize({ width: 1280, height: 860 });
    await page.getByRole("switch", { name: "Quick check before confirmations" }).click();
    await page.getByRole("button", { name: "Save", exact: true }).click(); // one Save per page (2026-12-18)
    await expect.poll(async () => (await harness.getState()).config.shell.quick_check_untrusted).toBe(true);
    expect(await page.locator("#quick-check-tip").getAttribute("aria-label")).toBe(tip);
  } finally {
    await harness.stop();
  }
});

// Item 3c0: the experimental "Merge summaries after" row ships off (0), saves with the page's
// Save, and fits at the three window sizes.
test("3c0 merge summaries after is an Experimental number, off by default, saved by Save", async ({}, testInfo) => {
  test.setTimeout(120_000);
  const root = await mkdtemp(join(tmpdir(), "agentb-3c0-"));
  const exe = join(root, "Agent_b.exe");
  await run(join(repo, ".tools", "go", "bin", "go.exe"), ["build", "-o", exe, "./cmd/harness"], { cwd: repo, windowsHide: true });
  const harness = await start({ exe, appRoot: repo, data: join(root, "data") });
  try {
    const page = await harness.context.newPage();
    const { auditLayoutSnapshot, collectLayoutSnapshot } = await import("../layout-gate.mjs");
    for (const [name, width, height] of [["wide", 1920, 1080], ["standard", 1280, 860], ["smallest", 304, 254]]) {
      await page.setViewportSize({ width, height });
      await page.goto(`${harness.base}/chat?setup=skip#settings/advanced`);
      const box = page.getByRole("spinbutton", { name: "Merge summaries after" });
      await expect(box).toHaveValue("0");
      await expect(page.locator(".settings-content")).toContainText("May help a long chat stay coherent through repeated compaction.");
      await box.scrollIntoViewIfNeeded();
      expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, ".settings-content"))).toEqual([]);
      await page.screenshot({ path: testInfo.outputPath(`merge-summaries-${name}.png`) });
    }
    await page.setViewportSize({ width: 1280, height: 860 });
    const box = page.getByRole("spinbutton", { name: "Merge summaries after" });
    await box.fill("10");
    expect((await harness.getState()).config.context.merge_summaries_after || 0).toBe(0); // nothing saves on its own
    await page.getByRole("button", { name: "Save", exact: true }).click();
    await expect.poll(async () => (await harness.getState()).config.context.merge_summaries_after).toBe(10);
    await page.reload();
    await expect(page.getByRole("spinbutton", { name: "Merge summaries after" })).toHaveValue("10");
    await page.getByRole("spinbutton", { name: "Merge summaries after" }).fill("0");
    await page.getByRole("button", { name: "Save", exact: true }).click();
    await expect.poll(async () => (await harness.getState()).config.context.merge_summaries_after || 0).toBe(0);
  } finally {
    await harness.stop();
  }
});
