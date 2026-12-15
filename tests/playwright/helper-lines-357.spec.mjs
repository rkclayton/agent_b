import { expect, test } from "@playwright/test";
import { mkdir } from "node:fs/promises";
import { join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

// Item 357 check 4: four running helpers, one line each, in the working line's own element and
// styles, at 1280x860 and 304x254: nothing overlaps, nothing is clipped, nothing leaves the window.
const repo = resolve(fileURLToPath(new URL("../..", import.meta.url)));
const css = ["tokens.css", "chat.css"].map((name) => join(repo, "web", "css", name));
const lines = ["helper 1 — thinking · 141 tok/s · 1m 30s", "helper 2 — running read_file · 1m 30s", "helper 3 — running search · 1m 29s", "helper 4 — thinking · 38 tok/s · 1m 29s"].join("\n");

for (const [width, height] of [[1280, 860], [304, 254]]) {
  test(`four helpers fit the working line at ${width}x${height} 357`, async ({ browser }) => {
    const page = await browser.newPage({ viewport: { width, height } });
    await page.setContent(`<!doctype html><html><head></head><body><div class="chat-work-fold"><div class="chat-work-summary"><button class="chat-work-summary-toggle"><span class="chat-work-status helper-lines"></span></button></div></div></body></html>`);
    for (const path of css) await page.addStyleTag({ path });
    expect(await page.locator(".chat-work-status").evaluate((node) => getComputedStyle(node).whiteSpace)).toBe("pre");
    await page.locator(".chat-work-status").evaluate((node, text) => { node.textContent = text; }, lines);
    const measured = await page.evaluate(() => {
      const status = document.querySelector(".chat-work-status"), toggle = status.parentElement;
      const box = status.getBoundingClientRect();
      const range = document.createRange(); range.selectNodeContents(status);
      const rows = [...range.getClientRects()].map((rect) => [Math.round(rect.top), Math.round(rect.bottom)]);
      return { right: box.right, clipped: status.scrollWidth > toggle.clientWidth + 1, outside: box.right > innerWidth + 1, rows };
    });
    const out = join(repo, "captures", "review");
    await mkdir(out, { recursive: true });
    await page.screenshot({ path: join(out, `357-four-helpers-${width}x${height}.png`) });
    expect(measured.clipped || measured.outside, JSON.stringify(measured)).toBe(false);
    const tops = [...new Set(measured.rows.map(([top]) => top))];
    expect(tops.length, JSON.stringify(measured)).toBe(4);
    await page.close();
  });
}
