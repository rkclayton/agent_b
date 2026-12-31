import { expect, test } from "@playwright/test";
import { auditLayoutSnapshot, collectLayoutSnapshot } from "../layout-gate.mjs";
import { chat, servePage } from "../page-fixture.mjs";

async function withList(browser, { pinned = true, closedGroups = [] }, run) {
  const sessions = {
    garden: chat("garden", { workspace: "C:/work/Garden", label: "Greenhouse notes" }),
    studio: chat("studio", { workspace: "C:/work/Studio", label: "Studio checklist" }),
  };
  const fixture = await servePage({
    selected: "studio",
    state: { sessions, config: { agents: [{ name: "agent_b", b: "one" }], connections: [] } },
    tree: {
      categories: [{ id: "pinned", name: "Pinned" }],
      chats: [{ id: "garden" }, { id: "studio", categories: pinned ? ["pinned"] : [] }],
    },
    storage: { "agentb.chat-list": { closedGroups, width: 240 } },
  });
  const page = await browser.newPage({ viewport: { width: 1280, height: 860 } });
  try {
    await page.goto(fixture.url + "?setup=skip");
    const list = page.locator(".chat-list");
    await expect(list.locator(".chat-list-folder")).toHaveCount(3);
    await page.evaluate(() => document.fonts.ready);
    await run({ page, list });
  } finally {
    await page.close();
    await fixture.close();
  }
}

test("folders start the list with no Recent heading or empty Pinned group", async ({ browser }, info) => {
  await withList(browser, { pinned: false }, async ({ page, list }) => {
    await expect(list.locator("summary").filter({ hasText: /^Recent$/ })).toHaveCount(0, { timeout: 1000 });
    await expect(list.locator(":scope > .chat-list-folder")).toHaveCount(3);
    await expect(list.locator('[data-category="pinned"]')).toHaveCount(0);
    expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, ".chat-list"))).toEqual([]);
    await list.screenshot({ path: info.outputPath("nothing-pinned.png") });
  });
});

test("old closed Recent state leaves each folder accessible and keeps its own state", async ({ browser }) => {
  await withList(browser, { closedGroups: ["recent", "recent:c:/work/garden"] }, async ({ page, list }) => {
    await expect(list.locator(".chat-list-folder > summary:visible")).toHaveCount(3, { timeout: 1000 });
    await expect(list.locator('[data-folder="c:/work/garden"] > summary')).toHaveAttribute("aria-expanded", "false");
    await expect(list.locator('[data-folder="c:/work/studio"] > summary')).toHaveAttribute("aria-expanded", "true");
    expect(await page.evaluate(() => JSON.parse(localStorage.getItem("agentb.chat-list")).closedGroups)).toEqual(["recent:c:/work/garden"]);
  });
});

test("Pinned shows a down arrow open and a right arrow closed", async ({ browser }, info) => {
  await withList(browser, {}, async ({ page, list }) => {
    const group = list.locator('[data-category="pinned"]');
    const heading = group.locator("summary");
    const arrow = heading.locator(".chat-list-group-arrow");
    await expect(heading).toHaveAttribute("aria-expanded", "true");
    await expect(arrow).toBeVisible({ timeout: 1000 });
    expect(await arrow.evaluate(node => getComputedStyle(node).transform)).toBe("none");
    expect(auditLayoutSnapshot(await page.evaluate(collectLayoutSnapshot, '[data-category="pinned"] > summary'))).toEqual([]);
    await list.screenshot({ path: info.outputPath("pinned-open.png") });
    await heading.click();
    await expect(heading).toHaveAttribute("aria-expanded", "false");
    expect(await arrow.evaluate(node => getComputedStyle(node).transform)).toBe("matrix(0, -1, 1, 0, 0, 0)");
    await list.screenshot({ path: info.outputPath("pinned-closed.png") });
  });
});
