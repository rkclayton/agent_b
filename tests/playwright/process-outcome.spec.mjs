import { expect, test } from "@playwright/test";
import { execFile } from "node:child_process";
import { mkdtemp } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { promisify } from "node:util";
import { start } from "../ui-harness.mjs";

test("a delivered wait preserves the actual failed verification in live chat and after reopen", async ({}, testInfo) => {
  test.setTimeout(180_000);
  const repo = resolve(".");
  const root = await mkdtemp(join(tmpdir(), "agentb-process-outcome-"));
  const exe = join(root, "Agent_b.exe");
  await promisify(execFile)(join(repo, ".tools", "go", "bin", "go.exe"),
    ["build", "-o", exe, "./cmd/harness"], { cwd: repo, windowsHide: true });
  const fixture = await start({ exe, appRoot: repo, data: join(root, "data"), configure: cfg => cfg.agents[0].toolset.push("process") });
  try {
    const page = await fixture.context.newPage();
    const [session] = Object.keys(fixture.initial.sessions);
    await page.goto(`${fixture.base}/chat?setup=skip&session=${encodeURIComponent(session)}`);
    const composer = page.locator("#chat-task");
    await composer.fill("acceptance: failed picker verification");
    await composer.press("Enter");
    await expect(page.locator(".chat-response-answer").getByText("ui harness reply")).toBeVisible();
    const group = page.locator(".chat-work-command > summary");
    const openWork = async () => {
      const disclosure = page.locator(".chat-work-summary-toggle").first();
      await expect(disclosure).toBeVisible();
      if (await disclosure.getAttribute("aria-expanded") !== "true") await disclosure.click();
      await expect(group).toContainText("Exit 1");
      await expect(group).toHaveClass(/\balarm\b/);
      await expect(disclosure).toContainText("ran a command");
    };
    await openWork();
    await group.click();
    const wait = page.locator(".tool-tick").filter({ hasText: "Exit 1" }).first();
    await wait.click();
    await expect(page.locator(".tool-detail").filter({ hasText: "fixture picker failed" })).toBeVisible();
    await page.reload();
    await openWork();
    for (const [width, height] of [[304, 254], [1280, 860], [1920, 1080]]) {
      await page.setViewportSize({ width, height });
      if (width === 304) await page.getByRole("separator", { name: "Collapse chats" }).press("Enter");
      await group.scrollIntoViewIfNeeded();
      const fits = await group.evaluate(node => {
        const box = node.getBoundingClientRect();
        return box.width > 0 && box.left >= 0 && box.right <= innerWidth + 1;
      });
      expect(fits).toBe(true);
      await page.screenshot({ path: testInfo.outputPath(`process-outcome-${width}.png`) });
    }
  } finally {
    await fixture.stop();
  }
});
