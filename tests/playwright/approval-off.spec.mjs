// Item 3dh: a saved approval "off" loads as "Outside the chat's folder", and the person is told once.
import { execFile } from "node:child_process";
import { mkdtemp } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";
import { expect, test } from "@playwright/test";
import { start } from "../ui-harness.mjs";
import { auditLayoutSnapshot, collectLayoutSnapshot } from "../layout-gate.mjs";
import { removeTreeWithinAllowedRoots } from "../../tools/removal-guard.mjs";

const repo = resolve(fileURLToPath(new URL("../../", import.meta.url)));
let root, exe;

test.beforeAll(async () => {
  root = await mkdtemp(join(tmpdir(), "agentb-approval-off-"));
  exe = process.env.AGENTB_TEST_EXE || join(root, "Agent_b.exe");
  if (!process.env.AGENTB_TEST_EXE) await promisify(execFile)(join(repo, ".tools", "go", "bin", "go.exe"), ["build", "-o", exe, "./cmd/harness"], { cwd: repo, windowsHide: true });
});
test.afterAll(async () => { if (root) await removeTreeWithinAllowedRoots(root, [tmpdir()]); });

test("a saved approval Off has a new name and is explained once", async () => {
  test.setTimeout(120_000);
  const app = await start({ exe, appRoot: repo, data: join(root, "off"), configure(config) { config.approval = { ...config.approval, mode: "off" }; } });
  try {
    const page = await app.context.newPage();
    await page.goto(`${app.base}/chat?setup=skip`);
    const note = page.locator(".approval-off-note");
    await expect(note).toContainText("Outside the chat's folder");
    for (const [width, height] of [[304, 430], [1280, 860], [1920, 1080]]) {
      await page.setViewportSize({ width, height });
      if (process.env.PROOF) await page.screenshot({ path: join(process.env.PROOF, `approval-off-${width}.png`) });
      expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, ".approval-off-note")), `the note at ${width}`).toEqual([]);
    }
    await page.setViewportSize({ width: 1280, height: 860 });
    await page.keyboard.press("Escape");
    await expect(note).toHaveCount(0);
    await page.goto(`${app.base}/chat?setup=skip#settings/permissions`);
    const choices = page.locator('[data-action="config-choice"][data-path="approval.mode"]');
    await expect(choices).toHaveText(["Outside the chat's folder", "File changes and commands", "Every tool"]);
    await expect(choices.first()).toHaveClass(/selected/);
    if (process.env.PROOF) await page.screenshot({ path: join(process.env.PROOF, "approval-choices.png") });
    await page.reload();
    await expect(choices.first()).toBeVisible();
    await expect(note).toHaveCount(0);
  } finally { await app.stop(); }
});
