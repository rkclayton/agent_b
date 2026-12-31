import { expect, test } from "@playwright/test";
import { chat, servePage } from "../page-fixture.mjs";
import { collectLayoutSnapshot, auditLayoutSnapshot } from "../layout-gate.mjs";

for (const scale of [1, 2]) {
  test(`running names stay aligned in a folder and in Pinned at ${scale * 100}% zoom`, async ({ browser }, info) => {
    const sessions = {
      busy: chat("busy", { label: "Android release", run: { status: "running", run_id: "build" } }),
      idle: chat("idle", { label: "Calendar" }),
    };
    const tree = {
      categories: [{ id: "pinned", name: "Pinned" }],
      chats: Object.keys(sessions).map(id => ({ id, categories: ["pinned"] })),
    };
    const fixture = await servePage({ selected: "idle", state: { sessions }, tree });
    const page = await browser.newPage({
      viewport: { width: 1920 / scale, height: 1080 / scale }, deviceScaleFactor: scale,
    });
    try {
      await page.goto(fixture.url + "?setup=skip");
      const panel = page.locator(".chat-list-panel");
      await expect(panel.locator(".chat-list-working")).toHaveCount(2);
      await page.evaluate(() => document.fonts.ready);
      await panel.screenshot({ path: info.outputPath("names.png") });
      for (const group of [".chat-list-folder", '[data-category="pinned"]']) {
        const rows = panel.locator(group + " > .chat-list-row");
        await expect(rows).toHaveCount(2);
        const read = id => panel.locator(`${group} > .chat-list-row[data-session="${id}"]`).evaluate(row => {
          const range = document.createRange();
          range.selectNodeContents(row.querySelector(".chat-list-name"));
          const dots = [...row.querySelectorAll(".chat-list-working i")];
          return {
            left: range.getBoundingClientRect().left,
            dots: dots.map(dot => dot.getBoundingClientRect().right),
          };
        });
        const busy = await read("busy"), idle = await read("idle");
        console.log(group, { busy, idle });
        expect(busy.dots).toHaveLength(3);
        expect(idle.dots).toHaveLength(0);
        expect.soft(Math.abs(busy.left - idle.left), group).toBeLessThanOrEqual(0.5);
        expect(Math.max(...busy.dots)).toBeLessThan(busy.left);
      }
      expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, ".chat-list-panel"))).toEqual([]);
    } finally {
      await page.close();
      await fixture.close();
    }
  });
}
