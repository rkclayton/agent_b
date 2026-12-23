// item 3c3: removing a model is a labelled Remove beside its name, in view without scrolling the
// Models table sideways, at every window size; it asks to confirm and removes the model.
import { expect, test } from "@playwright/test";
import { execFile } from "node:child_process";
import { mkdtemp } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";

import { start } from "../ui-harness.mjs";
import { auditLayoutSnapshot, collectLayoutSnapshot } from "../layout-gate.mjs";

const repo = resolve(fileURLToPath(new URL("../..", import.meta.url)));

test("3c3 every model row has Remove beside its name", async ({}, testInfo) => {
  test.setTimeout(300_000);
  const root = await mkdtemp(join(tmpdir(), "agentb-3c3-"));
  const exe = join(root, "Agent_b.exe");
  await promisify(execFile)(join(repo, ".tools", "go", "bin", "go.exe"), ["build", "-o", exe, "./cmd/harness"], { cwd: repo, windowsHide: true });
  const f = await start({ exe, appRoot: repo, data: join(root, "data"), modelIDs: ["ui-harness", "second-model"], configure(config) {
    config.connections.push({ ...structuredClone(config.connections[0]), id: "second", label: "Second", model: "second-model" });
  } });
  try {
    const page = await f.context.newPage();
    await page.addInitScript(() => localStorage.setItem("agentb.chat-list", JSON.stringify({ hidden: true, width: 240 })));
    for (const [width, height] of [[304, 254], [1280, 860], [1920, 1080]]) {
      await page.setViewportSize({ width, height });
      await page.goto(`${f.base}/chat`);
      await page.evaluate(() => document.dispatchEvent(new CustomEvent("settings.open", { detail: { section: "agents" } })));
      const rows = page.locator(".model-list-item");
      await expect(rows).toHaveCount(2);
      for (const row of await rows.all()) {
        await row.click();
        const remove = page.locator('.model-detail [data-action="remove-connection"]');
        await remove.scrollIntoViewIfNeeded();
        await expect(remove).toHaveText("Remove");
        const box = await remove.boundingBox();
        expect(box.x >= 0 && box.x + box.width <= width).toBe(true);
      }
      expect(await page.locator(".model-master-detail").evaluate(node => node.scrollWidth - node.clientWidth)).toBe(0);
      expect(await page.locator(".model-master-detail").getByText("×", { exact: true }).count()).toBe(0);
      expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, ".model-list-item"))).toEqual([]);
      await page.screenshot({ path: testInfo.outputPath(`3c3-models-${width}.png`) });
    }
    await page.locator('[data-action="model-select"][data-id="second"]').click();
    await page.locator('[data-action="remove-connection"][data-id="second"]').click();
    const popover = page.locator(".confirm-popover");
    await expect(popover).toBeVisible();
    await page.screenshot({ path: testInfo.outputPath("3c3-confirm-1920.png") });
    await popover.locator('[data-action="confirm-proceed"]').click();
    await expect.poll(async () => (await f.getState()).config.connections.some(item => item.id === "second"), { timeout: 15_000 }).toBe(false);
    await expect(page.locator(".model-list-item")).toHaveCount(1);
  } finally {
    await f.stop();
  }
});
