// Item 34q: under Activity's two cards, the five most-used agents. The stats
// route answers fixed counters so the chart's figures are known; captures at
// three sizes, no horizontal scroll at 304 px, one sentence per row.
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
const names = ["UI", "Writer", "Reviewer", "Coder", "Planner", "Quiet", "Unused"];
const counters = {
  ui: { chats: 12, runs: 40, wall_ms: 7_200_000, turns: 90, prompt_tokens: 1000, cached_tokens: 400, completion_tokens: 500,
    generation_ms: 10000, generation_tokens: 433, generation_runs: 17, run_model_ms: 580, run_tool_ms: 310, run_waiting_ms: 110,
    worker_reliability: { completed: 29, model_failures: 2, harness_failures: 1 },
    tools: { shell: { calls: 20, failures: 5, last_used: "2026-01-01T12:00:00Z" }, read_file: { calls: 3 } } },
  writer: { chats: 3, runs: 9, wall_ms: 600_000 }, reviewer: { chats: 5, runs: 9, wall_ms: 600_000 },
  coder: { chats: 8, runs: 20, wall_ms: 3_000_000 }, planner: { chats: 2, runs: 2, wall_ms: 90_000 },
  quiet: { chats: 1, runs: 1, wall_ms: 30_000 }, unused: {},
};

test("the most-used agents sit under the activity cards", async ({}, testInfo) => {
  test.setTimeout(180_000);
  const root = await mkdtemp(join(tmpdir(), "agentb-34q-"));
  const exe = join(root, "Agent_b.exe");
  await run(join(repo, ".tools", "go", "bin", "go.exe"), ["build", "-o", exe, "./cmd/harness"], { cwd: repo, windowsHide: true });
  const harness = await start({ exe, appRoot: repo, data: join(root, "data"), configure: (config) => {
    const base = config.agents[0];
    for (const name of names.slice(1)) config.agents.push({ ...structuredClone(base), name });
  } });
  try {
    let singleAgent = false;
    await harness.context.route("**/api/stats/*", (route) => {
      const id = decodeURIComponent(new URL(route.request().url()).pathname.split("/").pop());
      return route.fulfill({ json: { agent: !singleAgent || id === "ui" ? counters[id] || {} : {} } });
    });
    const page = await harness.context.newPage();
    await page.setViewportSize({ width: 1280, height: 860 });
    await page.goto(`${harness.base}/chat?setup=skip#settings/activity`);
    const chart = page.locator("#activity-top");
    await expect(chart).toBeVisible({ timeout: 15_000 });
    const rows = chart.getByRole("listitem");
    await expect(rows).toHaveCount(5);
    expect(await rows.evaluateAll((items) => items.map((item) => item.getAttribute("aria-label")))).toEqual([
      "UI, ui-harness: 12 chats, 40 runs, 2.0 h working.",
      "Coder, ui-harness: 8 chats, 20 runs, 50.0 min working.",
      "Reviewer, ui-harness: 5 chats, 9 runs, 10.0 min working.",
      "Writer, ui-harness: 3 chats, 9 runs, 10.0 min working.",
      "Planner, ui-harness: 2 chats, 2 runs, 1.5 min working.",
    ]);
    // the open agent's row and its own Overall card show the same figures
    const overall = Object.fromEntries(await page.locator("#activity-overall tr").evaluateAll((trs) => trs.map((tr) => [tr.cells[0]?.textContent || tr.querySelector("th").textContent, tr.querySelector("td").textContent])));
    const first = await rows.first().locator(".activity-top-figure").allTextContents();
    expect(first).toEqual([overall.chats, overall.runs, overall["time working"]]);
    await expect(page.locator("#activity-average")).toContainText("43.3 tok/s (17 of 40 runs measured)");
    await expect(page.locator("#activity-overall")).toContainText("600 / 400");
    await expect(page.locator("#activity-ends .alarm").first()).toHaveText("2");
    await expect(page.locator("#activity-time-labels dd")).toHaveText(["58%", "31%", "11%"]);
    await expect(page.locator("#activity-tools th")).toHaveText(["shell", "read_file"]);
    await expect(page.locator("#activity-tools .alarm")).toHaveText("5 · 25%");
    await expect(page.locator("#activity-tools tr").first().locator("td").last()).toHaveAttribute("title", "2026-01-01T12:00:00Z");
    await expect(page.locator("#activity-unused")).toContainText("Never used");
    const cards = await page.locator(".activity-figures").boundingBox();
    const box = await chart.boundingBox();
    expect(box.y).toBeGreaterThanOrEqual(cards.y + cards.height - 1);
    expect(box.height).toBeLessThanOrEqual(cards.height);
    for (const [name, width, height] of [["wide", 1920, 1080], ["medium", 1280, 860], ["narrow", 304, 254]]) {
      await page.setViewportSize({ width, height });
      await chart.scrollIntoViewIfNeeded();
      const overflow = await page.evaluate(() => [...document.querySelectorAll("#activity-top, #activity-top *")].some((node) => node.scrollWidth > node.clientWidth + 1 && getComputedStyle(node).overflowX !== "hidden" && node.matches("#activity-top, .activity-top-row")));
      expect(overflow, `horizontal scroll at ${width}`).toBe(false);
      await page.screenshot({ path: testInfo.outputPath(`activity-top-${name}.png`) });
      await page.locator("#activity-tools-title").scrollIntoViewIfNeeded();
      expect(await page.locator(".activity-tools").evaluate((table) => table.scrollWidth <= table.clientWidth + 1)).toBe(true);
      await page.screenshot({ path: testInfo.outputPath(`activity-tools-${name}.png`) });
    }
    singleAgent = true;
    const singlePage = await harness.context.newPage();
    await singlePage.goto(`${harness.base}/chat?setup=skip#settings/activity`);
    await expect(singlePage.locator("#activity-tools tr")).toHaveCount(2);
    const singleChart = singlePage.locator("#activity-top");
    await expect(singleChart.getByRole("listitem", { includeHidden: true })).toHaveCount(1);
    await expect(singleChart).toBeHidden();
  } finally {
    await harness.stop();
  }
});
