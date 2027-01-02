import { test, expect } from "@playwright/test";
import { chat, servePage } from "../page-fixture.mjs";

test("a hidden tab or covered host pauses all chat motion until both return", async ({ page }) => {
  const session = chat("live", { run: { status: "running", run_id: "one" } });
  const fixture = await servePage({ selected: "live", state: { sessions: { live: session } } });
  try {
    await page.goto(fixture.url + "?setup=skip");
    await page.locator(".chat-list-working").first().waitFor();
    const running = () => page.evaluate(() => document.getAnimations().filter(a => a.playState === "running").length);
    expect(await running()).toBeGreaterThan(3);
    const intervals = await page.locator(".chat-list-working").first().evaluate(node =>
      node.getAnimations({ subtree: true }).flatMap(animation => {
        const frames = animation.effect.getKeyframes();
        const { duration } = animation.effect.getTiming();
        return frames.slice(0, -1).map((frame, i) => {
          const steps = frame.easing === "step-end" ? 1 : Number(/^steps\((\d+)/.exec(frame.easing)?.[1]);
          return duration * (frames[i+1].computedOffset - frame.computedOffset) / steps;
        });
      }));
    expect(intervals.length).toBeGreaterThan(6);
    for (const ms of intervals) expect(ms).toBeGreaterThanOrEqual(1000 / 15 - 0.001);
    const visibility = hidden => page.evaluate(value => {
      Object.defineProperty(document, "hidden", { configurable: true, value });
      document.dispatchEvent(new Event("visibilitychange"));
    }, hidden);
    await visibility(true);
    await expect.poll(running).toBe(0);
    await page.evaluate(() => document.documentElement.toggleAttribute("data-host-hidden", true));
    await visibility(false);
    expect(await running()).toBe(0);
    await page.evaluate(() => document.documentElement.removeAttribute("data-host-hidden"));
    await expect.poll(running).toBeGreaterThan(3);
  } finally {
    await page.close();
    await fixture.close();
  }
});

test("an empty setup robot has no running timeline", async ({ page }) => {
  const fixture = await servePage({ selected: "idle", state: { sessions: { idle: chat("idle", { runnable: false }) }, config: { connections: [] } } });
  try {
    await page.goto(fixture.url + "?setup=skip");
    await expect(page.locator(".well-robot")).toBeVisible();
    expect(await page.locator(".well-robot").evaluate(node => node.getAnimations({ subtree: true }).length)).toBe(0);
  } finally {
    await page.close();
    await fixture.close();
  }
});
