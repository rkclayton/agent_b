import { test, expect } from "@playwright/test";
import { chat, servePage } from "../page-fixture.mjs";
import { auditLayoutSnapshot, collectLayoutSnapshot } from "../layout-gate.mjs";

async function withList(browser, width, touch, run) {
  const workspace = "C:/work/A very long folder name reaching past the edge of the list";
  const sessions = {
    one: chat("one", { workspace, label: "A long running chat name reaching beyond the panel edge", run: { status: "running", run_id: "one" } }),
    two: chat("two", { workspace, label: "Notes", run: { status: "paused" } }),
    three: chat("three", { workspace: "C:/work/Studio" }),
  };
  const fixture = await servePage({
    selected: "one", state: { sessions, config: { agents: [{ name: "agent_b", b: "one" }], connections: [] } }, tree: { chats: Object.keys(sessions).map(id => ({ id })) },
    storage: { "agentb.chat-list": { width } },
  });
  const page = await browser.newPage({ viewport: { width: 1280, height: 760 }, hasTouch: touch });
  try {
    await page.goto(fixture.url + "?setup=skip");
    const panel = page.locator(".chat-list-panel");
    const row = panel.locator('[data-session="one"]');
    const heading = panel.locator(".chat-list-folder").filter({ has: page.locator('[data-session="one"]') }).locator(":scope > summary");
    await expect(row).toBeVisible();
    await page.evaluate(() => document.fonts.ready);
    await page.mouse.move(1100, 500);
    await run({ page, panel, heading, row });
  } finally {
    await page.close();
    await fixture.close();
  }
}

const actions = ".chat-list-more:visible, .chat-list-folder-new:visible";
const geometry = line => line.evaluate(node => {
  const name = node.querySelector(".chat-list-folder-name, .chat-list-name");
  const style = getComputedStyle(name), box = name.getBoundingClientRect();
  const end = box.right - parseFloat(style.paddingInlineEnd);
  const controls = [...node.querySelectorAll(".chat-list-more,.chat-list-folder-new")];
  return {
    start: box.left + parseFloat(style.paddingInlineStart), height: node.getBoundingClientRect().height,
    gap: node.getBoundingClientRect().right - end,
    cut: style.textOverflow === "ellipsis" && name.scrollWidth > name.clientWidth,
    clear: controls.every(button => end <= button.getBoundingClientRect().left + 0.5),
  };
});

for (const width of [240, 128, 25]) {
  test(`list actions follow one line at ${width}px and disappear during a drag`, async ({ browser }, info) => {
    await withList(browser, width, false, async ({ page, panel, heading, row }) => {
      const capture = name => panel.screenshot({ path: info.outputPath(name + ".png") });
      await capture("rest");
      await expect(panel.locator(actions)).toHaveCount(0, { timeout: 1000 });
      const folder = await geometry(heading), chat = await geometry(row);
      if (width >= 128) {
        expect(folder.gap).toBeLessThanOrEqual(4);
        expect(chat.gap).toBeLessThanOrEqual(4);
        expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, '.chat-list-folder:has([data-session="one"]) > summary'))).toEqual([]);
      }
      await heading.hover({ position: { x: 4, y: 12 } });
      await capture("heading");
      await expect(heading.locator(actions)).toHaveCount(2);
      await expect(panel.locator(actions)).toHaveCount(2);
      if (width >= 128) {
        expect(await geometry(heading)).toMatchObject({ start: folder.start, height: folder.height, clear: true, cut: true });
        expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, '.chat-list-folder:has([data-session="one"]) > summary'))).toEqual([]);
      }
      await row.hover({ position: { x: 4, y: 12 } });
      await expect(row.locator(actions)).toHaveCount(1);
      await expect(panel.locator(actions)).toHaveCount(1);
      if (width >= 128) {
        expect(await geometry(row)).toMatchObject({ start: chat.start, height: chat.height, clear: true, cut: true });
        await expect(row.locator(".chat-list-working i")).toHaveCount(3);
        await expect(panel.locator(".chat-list-needs")).toBeVisible();
        await row.locator(".chat-list-name").click();
        await page.mouse.move(1100, 500);
        await expect(panel.locator(actions)).toHaveCount(0);
        await heading.click();
        await page.mouse.move(1100, 500);
        await expect(panel.locator(actions)).toHaveCount(0);
      }
      await panel.locator(".chat-list-resize").hover();
      await page.mouse.down();
      await page.mouse.move(width + 14, (await heading.boundingBox()).y + 10);
      await expect(panel).toHaveClass(/resizing/);
      await expect(panel.locator(actions)).toHaveCount(0);
      await page.mouse.up();
    });
  });
}

test("heading actions are keyboard reachable and an open menu holds its line", async ({ browser }) => {
  await withList(browser, 240, false, async ({ page, heading }) => {
    for (let i = 0; i < 30 && !await heading.evaluate(el => el === document.activeElement); i++) {
      await page.keyboard.press("Tab");
    }
    await expect(heading).toBeFocused();
    await page.keyboard.press("Tab");
    const more = heading.locator(".chat-list-group-more");
    await expect(more).toBeFocused();
    await expect(more).toBeVisible();
    await page.keyboard.press("Tab");
    const plus = heading.locator(".chat-list-folder-new");
    await expect(plus).toBeFocused();
    await expect(plus).toBeVisible();
    await page.keyboard.press("Shift+Tab");
    await page.keyboard.press("Enter");
    await page.mouse.move(700, 300);
    await expect(page.getByRole("button", { name: "Remove from list" })).toBeVisible();
    await expect(heading.locator(actions)).toHaveCount(2);
    await page.keyboard.press("Escape");
    await heading.hover();
    await more.click();
    await page.mouse.move(700, 300);
    await expect(heading.locator(actions)).toHaveCount(2);
    await page.mouse.click(700, 300);
    await expect(heading.locator(actions)).toHaveCount(0);
  });
});

test("touch keeps the heading and row actions available", async ({ browser }) => {
  await withList(browser, 240, true, async ({ heading, row }) => {
    await expect(heading.locator(actions)).toHaveCount(2);
    await expect(row.locator(actions)).toHaveCount(1);
  });
});

test("the sidebar toolbar keeps its buttons together at the default and narrow widths", async ({ browser }, info) => {
  for (const width of [240, 128, 25]) {
    await withList(browser, width, false, async ({ panel }) => {
      const toolbar = panel.locator(".chat-list-top-actions");
      const layout = await toolbar.evaluate(node => {
        const gap = parseFloat(getComputedStyle(node).columnGap);
        const visible = [...node.querySelectorAll("button")].filter(button => button.checkVisibility());
        const boxes = visible.map(button => button.getBoundingClientRect());
        const bounds = node.getBoundingClientRect();
        return { labels: visible.map(button => button.getAttribute("aria-label")), gap,
          fits: boxes.every(box => box.left >= bounds.left && box.right <= bounds.right && box.width >= 24),
          intervals: boxes.slice(1).flatMap((box, i) => box.top === boxes[i].top ? [box.left - boxes[i].right] : []),
          rows: new Set(boxes.map(box => box.top)).size };
      });
      expect(layout.labels.slice(0, 4)).toEqual(["New chat", "Search chats", "Scheduled chats", "Archived chats"]);
      expect(layout.fits).toBe(true);
      expect(layout.rows).toBe(width === 240 ? 1 : width === 128 ? 2 : 4);
      for (const interval of layout.intervals) expect(interval).toBeCloseTo(layout.gap, 0);
      await panel.locator(".chat-list-top-row").screenshot({ path: info.outputPath(`toolbar-${width}.png`) });
    });
  }
});
