import { test, expect } from "@playwright/test";
import { decodePNG, encodePNG } from "../png.mjs";
import { chat, servePage } from "../page-fixture.mjs";

test("sent bubbles cover both etching layers during scroll", async ({ browser }, info) => {
  test.setTimeout(90000);
  const messages = Array.from({ length: 40 }, (_, i) => ({
    key: "message:" + i, type: "user", text: "Check the list.\n" + "Compare the dates and amounts. ".repeat(5)
  }));
  messages.at(-1).attachments = [{ path: "photo.png", name: "photo.png", bytes: 32 }, { path: "list.txt", name: "list.txt", bytes: 40 }];
  const current = chat("demo", { chat: messages, queued_message_ids: ["39"], queued_messages: 1, history_total: messages.length, history_end: messages.length });
  const fixture = await servePage({ selected: "demo", state: { sessions: { demo: current }, active: "demo" } });
  const page = await browser.newPage({ viewport: { width: 840, height: 520 } });
  try {
    await page.route("**/*photo.png*", route => route.fulfill({
      contentType: "image/png", body: encodePNG({ width: 1, height: 1, data: Buffer.from([60, 240, 138, 255]) })
    }));
    await page.goto(fixture.url + "?setup=skip");
    await page.locator(".chat-user .chat-bubble").first().waitFor();
    await page.evaluate(() => document.fonts.ready);
    await page.locator(".chat-user-queued .attachment-bubble").last().waitFor({ timeout: 3000 });
    await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(() => resolve()))));
    const hideText = await page.addStyleTag({ content: ".chat-user .chat-bubble, .chat-user .chat-bubble * { color: transparent !important }" });
    const colours = await page.evaluate(async () => (await import("/static/js/settings-chats.js")).BACKGROUND_COLORS.map(row => row[0]));
    expect(colours).toHaveLength(7);
    for (const colour of colours) for (const active of [false, true]) {
      await page.evaluate(async ({ colour, active }) => {
        (await import("/static/js/settings-chats.js")).applyBackground(colour);
        document.body.classList.toggle("run-active", active);
      }, { colour, active });
      for (let frame = 0; frame <= 5; frame++) {
        const { rects, fill, top } = await page.evaluate(async frame => {
          const log = document.querySelector("#chat-log");
          log.scrollTop = 100 + frame * 31;
          await new Promise(requestAnimationFrame);
          const bounds = log.getBoundingClientRect();
          const bubbles = [...log.querySelectorAll(".chat-user .chat-bubble")];
          const rects = bubbles.map(b => b.getBoundingClientRect().toJSON()).filter(r => r.top >= bounds.top && r.bottom <= bounds.bottom);
          return { rects, fill: getComputedStyle(bubbles[0]).backgroundColor.match(/\d+/g).map(Number), top: log.scrollTop };
        }, frame);
        expect(top).toBe(100 + frame * 31);
        expect(rects.length).toBeGreaterThan(0);
        const shot = decodePNG(await page.screenshot({ path: !frame ? info.outputPath(colour + "-" + active + ".png") : undefined }));
        let different = 0;
        for (const rect of rects) {
          // Exclude the border, inset highlight and rounded corners.
          expect(rect.width).toBeGreaterThan(200);
          for (let y = Math.ceil(rect.top) + 5; y < rect.bottom - 5; y++)
            for (let x = Math.ceil(rect.left) + 12; x < rect.right - 12; x++) {
              const at = 4 * (y * shot.width + x);
              if (fill.some((v, i) => shot.data[at + i] !== v)) different++;
            }
        }
        expect(different, [colour, active, frame].join(" ")).toBe(0);
      }
    }
    await hideText.evaluate(el => el.remove());
    const queued = page.locator(".chat-user-queued .chat-content");
    await queued.scrollIntoViewIfNeeded({ timeout: 3000 });
    await queued.locator("img").evaluate(img => img.decode());
    await expect(queued.locator(".attachment-bubble")).toHaveCount(2);
    const layer = await page.locator(".etch-current").evaluate(el => Number(getComputedStyle(el).zIndex));
    for (const z of await queued.locator("..").locator(".chat-bubble").evaluateAll(nodes => nodes.map(el => Number(getComputedStyle(el).zIndex)))) {
      expect(z).toBeGreaterThan(layer);
    }
    await page.screenshot({ path: info.outputPath("queued.png") });
  } finally { await page.close(); await fixture.close(); }
});
