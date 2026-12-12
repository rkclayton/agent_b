import { expect, test } from "@playwright/test";
import { execFile } from "node:child_process";
import { mkdtemp } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { promisify } from "node:util";
import { start } from "../ui-harness.mjs";

test("direct executable arguments remain visible in activity and fit the chat", async ({}, testInfo) => {
  test.skip(process.platform !== "win32", "the disposable model uses the Windows where utility");
  test.setTimeout(180_000);
  const repo = resolve(".");
  const root = await mkdtemp(join(tmpdir(), "agentb-direct-argv-"));
  const exe = join(root, "Agent_b.exe");
  await promisify(execFile)(join(repo, ".tools", "go", "bin", "go.exe"),
    ["build", "-o", exe, "./cmd/harness"], { cwd: repo, windowsHide: true });
  const fixture = await start({ exe, appRoot: repo, data: join(root, "data"), configure: cfg => cfg.agents[0].toolset.push("process") });
  try {
    const page = await fixture.context.newPage();
    const [session] = Object.keys(fixture.initial.sessions);
    await page.goto(`${fixture.base}/chat?setup=skip&session=${encodeURIComponent(session)}`);
    await page.locator("#chat-task").fill("acceptance: direct argv activity");
    await page.locator("#chat-task").press("Enter");
    await expect(page.locator(".chat-response-answer").getByText("ui harness reply")).toBeVisible();
    const openWork = async () => {
      const disclosure = page.locator(".chat-work-summary-toggle").first();
      await expect(disclosure).toBeVisible();
      if (await disclosure.getAttribute("aria-expanded") !== "true") await disclosure.click();
    };
    await openWork();
    const shell = page.locator(".tool-tick").filter({ hasText: "where.exe" }).first();
    const background = page.locator(".chat-work-command > summary").filter({ hasText: "where.exe" });
    await expect(shell).toBeVisible();
    await expect(background).toBeVisible();
    const expectedVector = JSON.stringify(["where.exe", 'fixture café & "quote"']);
    await expect(shell).toHaveAttribute("title", new RegExp("fixture café"));
    expect(await shell.getAttribute("title")).toContain(expectedVector);
    await shell.click();
    const details = page.locator(".tool-detail").filter({ hasText: "fixture café" }).first();
    await expect(details).toBeVisible();
    await expect(details).not.toContainText("fixtureOnly");
    for (const [width, height] of [[304, 254], [1280, 860], [1920, 1080]]) {
      await page.setViewportSize({ width, height });
      if (width === 304) await page.getByRole("separator", { name: "Collapse chats" }).press("Enter");
      await shell.scrollIntoViewIfNeeded();
      for (const row of [shell, details, background]) {
        expect(await row.evaluate(node => {
          const box = node.getBoundingClientRect();
          return box.width > 0 && box.left >= 0 && box.right <= innerWidth + 1 &&
            node.scrollWidth <= node.clientWidth + 1;
        })).toBe(true);
      }
      await page.screenshot({ path: testInfo.outputPath(`direct-argv-${width}.png`) });
      if (width === 304) {
        await details.evaluate(node => node.scrollIntoView({ block: "start" }));
        await page.screenshot({ path: testInfo.outputPath("direct-argv-304-arguments.png") });
      }
    }
    await page.reload();
    await openWork();
    await expect(shell).toBeVisible();
    expect(await shell.getAttribute("title")).toContain(expectedVector);
  } finally {
    await fixture.stop();
  }
});
