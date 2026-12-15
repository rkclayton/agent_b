import { expect, test } from "@playwright/test";
import { execFile } from "node:child_process";
import { mkdir, mkdtemp, readFile, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";
import { start } from "../ui-harness.mjs";
import { removeTreeWithinAllowedRoots } from "../../tools/removal-guard.mjs";

// Item 356 checks 1, 3 and 9: Evaluate running and finished, the Connections editor's words
// before and after, at 1280x860 and 304x254. AGENTB_CAPTURE_TAG names the build (before/after).
const run = promisify(execFile);
const repo = resolve(fileURLToPath(new URL("../..", import.meta.url)));
const tag = process.env.AGENTB_CAPTURE_TAG || "after";
const out = join(repo, "captures", "review");
let root, harness;
test.beforeAll(async () => {
  test.setTimeout(120_000);
  root = await mkdtemp(join(tmpdir(), "agentb-evaluate-playwright-"));
  const exe = join(root, "Agent_b.exe");
  await run(join(repo, ".tools", "go", "bin", "go.exe"), ["build", "-o", exe, "./cmd/harness"], { cwd: repo, windowsHide: true });
  harness = await start({ exe, appRoot: repo, data: join(root, "data"), modelIDs: ["alpha-model"], connectionModel: "alpha-model", agents: ["Private fixture"] });
});
test.afterAll(async () => {
  await harness?.stop();
  if (root) removeTreeWithinAllowedRoots(root, [tmpdir()], "evaluate Playwright cleanup");
});

const words = (page) => page.locator(".connection-editor").evaluate((node) => node.innerText.split(/\s+/).filter(Boolean));

async function openEditor(page) {
  await page.goto(`${harness.base}/chat#settings/models`);
  const row = page.locator('.model-row[data-id="ui"]');
  await expect(row).toBeVisible();
  if (await row.getAttribute("aria-expanded") !== "true") await row.click();
  await page.locator('[data-action="edit-model"][data-id="ui"]').click();
  await page.locator(".connection-defaults > summary").click();
  await expect(page.locator('[data-path$="max_concurrent"]')).toBeVisible();
}

// the words after that were not there before, counted as a multiset
const addedWords = (before, after) => {
  const left = new Map();
  for (const word of before) left.set(word, (left.get(word) || 0) + 1);
  return after.filter((word) => { const count = left.get(word) || 0; if (count) { left.set(word, count - 1); return false; } return true; });
};

test("Evaluate running and finished, words before and after 356", async () => {
  test.setTimeout(240_000);
  await mkdir(out, { recursive: true });
  const index = { tag, sizes: {} };
  for (const [width, height] of [[1280, 860], [304, 254]]) {
    const context = await harness.browser.newContext({ viewport: { width, height } });
    const page = await context.newPage();
    await openEditor(page);
    // a real connection has been tested before it is evaluated: its capability list is Test's
    if (width === 1280) {
      const probe = page.locator('[data-action="probe"][data-id="ui"]');
      await probe.click();
      await expect(probe).toHaveText("Test", { timeout: 60_000 });
      await page.waitForTimeout(500);
      if (!(await page.locator('[data-path$="max_concurrent"]').isVisible())) await page.locator(".connection-defaults > summary").click();
    }
    const before = await words(page);
    await page.screenshot({ path: join(out, `356-${tag}-idle-${width}x${height}.png`), fullPage: true });
    const recommendedBefore = page.locator('[data-action="recommended-connection"][data-id="ui"]');
    const measuring = page.locator('[data-action="measure-connection"][data-id="ui"]');
    if (width === 1280) {
      await measuring.click();
      await expect(measuring).toContainText("Stop");
      await page.screenshot({ path: join(out, `356-${tag}-running-${width}x${height}.png`), fullPage: true });
      await expect(measuring).toHaveText("Eval", { timeout: 180_000 });
      await page.waitForTimeout(500);
    }
    const after = await words(page);
    await page.screenshot({ path: join(out, `356-${tag}-finished-${width}x${height}.png`), fullPage: true });
    await recommendedBefore.click();
    await page.waitForTimeout(500);
    await page.screenshot({ path: join(out, `356-${tag}-recommended-${width}x${height}.png`), fullPage: true });
    const added = addedWords(before, after);
    index.sizes[`${width}x${height}`] = { before: before.length, after: after.length, grew: after.length - before.length, added: added.slice(0, 60) };
    await context.close();
  }
  const state = await harness.getState().catch(() => ({}));
  index.measurement = state?.config?.connections?.find((item) => item.id === "ui")?.measurement || null;
  await writeFile(join(out, `356-${tag}-index.json`), JSON.stringify(index, null, 2));
});
