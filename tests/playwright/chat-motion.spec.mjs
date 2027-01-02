import { test, expect } from "@playwright/test";
import { chat, servePage } from "../page-fixture.mjs";

test("a hidden tab or covered host pauses all chat motion until both return", async ({ page }) => {
  const session = chat("live", { run: { status: "running", run_id: "one" } });
  const fixture = await servePage({ selected: "live", state: { sessions: { live: session }, active: "live", config: { agents: [{ name: "agent_b", b: "one" }], connections: [] } } });
  try {
    await page.goto(fixture.url + "?setup=skip");
    await page.locator(".chat-list-working").first().waitFor();
    const running = () => page.evaluate(() => document.getAnimations().filter(a => a.playState === "running").length);
    expect(await running()).toBeGreaterThan(3);
    // Observe the live timelines on each display frame. A frozen robot
    // or an independently running sweep must both fail this check.
    const sample = () => page.evaluate(async () => {
      const animations = document.getAnimations().filter(a =>
        /^(agent-robot-|etch-current|scan-|chat-line-sweep)/.test(a.animationName));
      const previous = animations.map(a => a.currentTime);
      const times = [];
      const start = performance.now();
      while (performance.now() - start < 600) {
        await new Promise(resolve => requestAnimationFrame(resolve));
        const changed = animations.map((a, i) => {
          const delta = a.currentTime - previous[i];
          previous[i] = a.currentTime;
          return delta;
        });
        if (changed.some(Boolean)) times.push(changed);
      }
      return { names: animations.map(a => a.animationName), times };
    });
    await page.locator("body.run-active .etch-current").waitFor({ timeout: 5000 });
    await page.waitForFunction(() => document.getAnimations().some(a => a.animationName === "chat-line-sweep") &&
      document.getAnimations().filter(a => a.animationName).every(a => a.playbackRate === 0), null, { timeout: 5000 });
    const { names, times } = await sample();
    expect(names).toContain("etch-current");
    expect(names).toContain("scan-1");
    expect(names).toContain("chat-line-sweep");
    expect(names.some(name => name.startsWith("agent-robot-"))).toBeTruthy();
    expect(times.length).toBeGreaterThan(0);
    for (const deltas of times) {
      expect(Math.min(...deltas), JSON.stringify({ names, deltas })).toBeGreaterThan(0);
      expect(Math.max(...deltas) - Math.min(...deltas)).toBeLessThan(1);
    }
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
    expect((await sample()).times.length).toBeGreaterThan(0);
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
