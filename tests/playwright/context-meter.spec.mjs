// Item 34c: the context meter's track, colours and event-driven easing. The
// selected chat's budget is moved through the app's own snapshot path.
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

test("the context meter eases only on real changes", async ({}, testInfo) => {
  test.setTimeout(120_000);
  const root = await mkdtemp(join(tmpdir(), "agentb-34c-"));
  const exe = join(root, "Agent_b.exe");
  await run(join(repo, ".tools", "go", "bin", "go.exe"), ["build", "-o", exe, "./cmd/harness"], { cwd: repo, windowsHide: true });
  const harness = await start({ exe, appRoot: repo, data: join(root, "data") });
  try {
    const page = await harness.context.newPage();
    await page.setViewportSize({ width: 1280, height: 860 });
    await page.goto(`${harness.base}/chat?setup=skip`);
    await page.locator("#chat-budget").waitFor();
    const set = (patch) => page.evaluate(async (patch) => {
      const bus = await import(performance.getEntriesByType("resource").map((entry) => entry.name).find((name) => name.endsWith("/js/bus.js")));
      const id = bus.store.selection.session_id;
      const current = bus.store.sessions[id];
      const next = { ...current, run: { ...(current.run || {}), status: "running" }, ...patch, budget: { ...(current.budget || {}), ...(patch.budget || {}) } };
      bus.reduce({ type: "snapshot", data: { sessions: { ...bus.store.sessions, [id]: next } } });
      const meter = document.querySelector("#chat-budget"), fill = meter.querySelector(".chat-budget-fill");
      const extent = next.budget.n_ctx || next.budget.ceiling + next.budget.reserve;
      const reserved = extent > 0 ? next.budget.reserve / extent : 0;
      const want = Math.min(1, next.budget.used_est / next.budget.ceiling) * (1 - reserved) * 100;
      for (let tries = 0; tries < 60 && Math.abs(parseFloat(fill.style.width) - want) > .001; tries++) await new Promise((done) => requestAnimationFrame(done));
      return { classes: meter.className, width: fill.style.width, transition: getComputedStyle(fill).transitionDuration,
        animation: getComputedStyle(fill).animationName, track: getComputedStyle(meter).backgroundImage,
        stripe: meter.querySelector(".chat-budget-reserve").getBoundingClientRect().width / meter.getBoundingClientRect().width };
    }, patch);

    const empty = await set({ budget: { used_est: 0, ceiling: 32000, reserve: 0, n_ctx: 0 }, compaction_count: 0 });
    expect(empty.track).toContain("linear-gradient");
    expect(empty.stripe).toBe(0);
    await page.locator("#chat-budget").screenshot({ path: testInfo.outputPath("meter-empty.png") });
    const first = await set({ budget: { used_est: 4000, ceiling: 32000 } });
    expect(first.classes).toContain("grow");
    expect(first.transition).toContain("0.2s");
    await page.locator("#chat-budget").screenshot({ path: testInfo.outputPath("meter-low.png") });
    // a new limit alone jumps
    const limit = await set({ budget: { used_est: 4000, ceiling: 16000 } });
    expect(limit.classes).not.toContain("easing");
    // a drop without a compaction jumps; a confirmed compaction eases back
    const drop = await set({ budget: { used_est: 3000, ceiling: 16000 } });
    expect(drop.classes).not.toContain("easing");
    await set({ budget: { used_est: 15000, ceiling: 16000 } });
    await page.locator("#chat-budget").screenshot({ path: testInfo.outputPath("meter-near-full.png") });
    const compacted = await set({ budget: { used_est: 5000, ceiling: 16000 }, compaction_count: 1 });
    expect(compacted.classes).toContain("compact");
    expect(compacted.width).toBe(`${(5000 / 16000) * 100}%`);
    const over = await set({ budget: { used_est: 17000, ceiling: 16000 } });
    expect(over.classes).toContain("over");
    await page.locator("#chat-budget").screenshot({ path: testInfo.outputPath("meter-over.png") });
    const compacting = await set({ activity: { stage: "compact", stage_state: "enter" },
      budget: { used_est: 15000, ceiling: 16000, n_ctx: 20000, reserve: 4000 } });
    expect(compacting.animation).toBe("context-sweep");
    expect(compacting.stripe).toBeCloseTo(.2, 3);
    expect(compacting.width).toBe("75%");
    // reduced motion: same end state, no movement
    await page.emulateMedia({ reducedMotion: "reduce" });
    const still = await set({ budget: { used_est: 18000, ceiling: 32000, n_ctx: 0, reserve: 0 } });
    expect(still.transition).toBe("0s");
    expect(still.animation).toBe("none");
    expect(still.width).toBe(`${(18000 / 32000) * 100}%`);
    // the tooltip keeps its figures
    await page.locator("#chat-budget").hover();
    await expect(page.locator(".chat-budget-tip")).toContainText("18,000");
  } finally {
    await harness.stop();
  }
});
