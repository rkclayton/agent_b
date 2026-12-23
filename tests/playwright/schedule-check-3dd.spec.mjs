// item 3dd: a job's page says what is read before each run and how its last due times went, and
// the person picks the service and the read there. Captures at the three window sizes.
import { expect, test } from "@playwright/test";
import { execFile } from "node:child_process";
import { copyFile, mkdtemp } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";

import { start } from "../ui-harness.mjs";
import { auditLayoutSnapshot, collectLayoutSnapshot } from "../layout-gate.mjs";

const repo = resolve(fileURLToPath(new URL("../..", import.meta.url)));

test("3dd a job is set to run only when a service returns something", async ({}, testInfo) => {
  test.setTimeout(300_000);
  const root = await mkdtemp(join(tmpdir(), "agentb-3dd-"));
  const exe = join(root, "Agent_b.exe");
  if (process.env.AGENTB_TEST_EXE) await copyFile(process.env.AGENTB_TEST_EXE, exe);
  else await promisify(execFile)(join(repo, ".tools", "go", "bin", "go.exe"), ["build", "-o", exe, "./cmd/harness"], { cwd: repo, windowsHide: true });
  const f = await start({ exe, appRoot: repo, data: join(root, "data") });
  try {
    const page = await f.context.newPage();
    const at = (minute) => new Date(2026, 11, 23, 11, minute).toISOString();
    const job = { id: "fixture", name: "Alert emails", schedule: "every 5m", next_run: at(25), last_run: at(10), last_duration_ms: 41000, last_outcome: "done", attach: false };
    const checks = [{ service: "tracker", operations: ["listAssigned", "listOpen"] }, { service: "watcher", path: true }];
    const sent = [];
    await page.route("**/api/schedules", async (route) => {
      if (route.request().method() === "POST") {
        const body = route.request().postDataJSON();
        sent.push(body);
        if (body.check?.service) Object.assign(job, { check: body.check, recent: [
          { at: at(20), outcome: "nothing" }, { at: at(15), outcome: "check_failed", reason: "HTTP 500" }, { at: at(10), outcome: "ran" }] });
        else { delete job.check; delete job.recent; }
      }
      await route.fulfill({ json: { jobs: [{ ...job, owner: chat }], checks } });
    });
    let chat = "";
    await page.goto(`${f.base}/chat`);
    await page.locator("#chat-task").fill("What is waiting?");
    await page.keyboard.press("Enter");
    chat = await page.locator(".chat-list-row[data-session]").first().getAttribute("data-session", { timeout: 20000 });
    await page.reload();
    const robot = page.locator(".chat-schedule-robot").first();
    const menu = page.locator(".chat-schedule-menu");
    const look = async (name) => {
      for (const [width, height] of [[304, 254], [1280, 860], [1920, 1080]]) {
        await page.setViewportSize({ width, height });
        await page.evaluate(() => document.fonts.ready);
        await page.screenshot({ path: testInfo.outputPath(`3dd-${name}-${width}.png`) });
        expect.soft(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, ".chat-schedule-menu")), `${name} ${width}`).toEqual([]);
      }
      await page.setViewportSize({ width: 1280, height: 860 });
    };
    await robot.click();
    await expect(menu).not.toContainText("Only run when");
    await menu.getByRole("button", { name: "Edit schedule" }).click();
    const service = menu.getByLabel("Only run when: service");
    await expect(service).toHaveValue("");
    await expect(menu.getByText("returns something")).toBeHidden();
    await service.selectOption("tracker");
    await expect(menu.getByLabel("Only run when: what to read").locator("option")).toHaveText(["listAssigned", "listOpen"]);
    await service.selectOption("watcher");
    await menu.getByLabel("Only run when: path to read").fill("agent/pending");
    for (const box of [menu.getByLabel("Local time and recurrence"), service, menu.getByLabel("Only run when: path to read")]) {
      const [ink, ground] = await box.evaluate(node => [getComputedStyle(node).color, getComputedStyle(node).backgroundColor]);
      const light = colour => colour.match(/\d+/g).slice(0, 3).reduce((sum, part) => sum + Number(part), 0);
      expect(light(ink) - light(ground)).toBeGreaterThan(300); // read on the dark theme
    }
    await look("edit");
    await menu.getByRole("button", { name: "Save" }).click();
    expect(sent.at(-1)).toMatchObject({ action: "update", schedule: "", check: { service: "watcher", operation: "agent/pending" } });
    await robot.click();
    await expect(menu).toContainText("Only run when watcher · agent/pending returns something");
    await expect(menu.locator(".chat-schedule-recent li > span")).toHaveText(["Checked, nothing pending", "Check failed · HTTP 500", "Ran"]);
    await look("recent");
    await menu.getByRole("button", { name: "Edit schedule" }).click();
    await expect(menu.getByLabel("Only run when: path to read")).toHaveValue("agent/pending");
    await service.selectOption("");
    await menu.getByRole("button", { name: "Save" }).click();
    expect(sent.at(-1).check.service).toBe("");
    await robot.click();
    await expect(menu).not.toContainText("Only run when");
  } finally { await f.stop(); }
});
