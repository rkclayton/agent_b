// Item 349 check 2: a wide table, a long address and a long code line never
// make the chat or its content scroll sideways; every value stays readable
// and copying the reply keeps its exact text. Item 36e rule 7: a table wider than
// the column scrolls sideways inside its own well, the one region allowed to.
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

const sideways = (page) => page.evaluate(() => {
  const found = [];
  for (const node of [document.scrollingElement, ...document.querySelectorAll("#chat-log, #chat-log *")]) {
    if (!node || node.clientWidth === 0 || node.matches?.("[data-layout-scroller=table-well]")) continue;
    const style = getComputedStyle(node);
    const scrolls = /auto|scroll/.test(style.overflowX) && node.scrollWidth > node.clientWidth + 1;
    const root = node === document.scrollingElement && node.scrollWidth > node.clientWidth + 1;
    if (scrolls || root) found.push(`${node.tagName.toLowerCase()}.${String(node.className).slice(0, 40)} ${node.scrollWidth}>${node.clientWidth}`);
  }
  return found;
});

test("wide replies never make the chat scroll sideways", async ({}, testInfo) => {
  test.setTimeout(180_000);
  const root = await mkdtemp(join(tmpdir(), "agentb-349-"));
  const exe = join(root, "Agent_b.exe");
  await run(join(repo, ".tools", "go", "bin", "go.exe"), ["build", "-o", exe, "./cmd/harness"], { cwd: repo, windowsHide: true });
  const harness = await start({ exe, appRoot: repo, data: join(root, "data") });
  try {
    const page = await harness.context.newPage();
    await page.setViewportSize({ width: 1280, height: 860 });
    await page.goto(`${harness.base}/chat?setup=skip`);
    await page.locator("#chat-task").fill("wide content fixture");
    await page.locator("#chat-task").press("Enter");
    await expect(page.getByText("Summary first.")).toBeVisible({ timeout: 30_000 });
    // browser zoom of 200% at 1280 x 860 is a 640 x 430 CSS viewport
    for (const [name, width, height] of [["wide", 1280, 860, 1], ["medium", 800, 620, 1], ["narrow", 390, 700, 1], ["phone", 304, 700, 1], ["zoomed-200", 640, 430, 1]]) {
      await page.setViewportSize({ width, height });
      await page.waitForTimeout(150);
      const found = await sideways(page);
      await page.screenshot({ path: testInfo.outputPath(`overflow-${name}.png`) });
      expect(found, `sideways scrolling at ${name}`).toEqual([]);
      // every value is still in the page
      for (const value of ["checkout-payments-gateway-6", "platform-reliability-team-3", "1422", "still open for this service 6"]) {
        await expect(page.locator("#chat-log")).toContainText(value);
      }
    }
  } finally {
    await harness.stop();
  }
});
