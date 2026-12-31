import { expect, test } from "@playwright/test";
import { chat, servePage } from "../page-fixture.mjs";

const folderPath = "C:/work/Archive plans";

test("an older folder keeps every chat until archived and restores it from Chats", async ({ browser }) => {
  const sessions = Object.fromEntries(Array.from({ length: 51 }, (_, i) => {
    const id = `chat-${i}`;
    return [id, chat(id, {
      workspace: i < 30 ? folderPath : "C:/work/Studio",
      last_activity: new Date(Date.UTC(2026, 0, 1, i)).toISOString(),
    })];
  }));
  // Put the older folder on the second startup page, as it would be on a large PC list.
  const firstPage = Object.fromEntries(Object.entries(sessions).slice(30));
  const secondPage = Object.fromEntries(Object.entries(sessions).slice(0, 30));
  const tree = { chats: Object.keys(sessions).map(id => ({ id, name: id })) };
  const fixture = await servePage({
    selected: "chat-50", tree,
    state: { sessions: firstPage, sessions_next: "older", config: { agents: [{ name: "agent_b", b: "one" }] } },
    api: { "/api/sessions": { sessions: secondPage, next: "" } },
  });
  const page = await browser.newPage({ viewport: { width: 1280, height: 860 } });
  try {
    await page.route("**/api/chats/tree", async route => {
      if (route.request().method() === "GET") return route.continue();
      const { action, id } = route.request().postDataJSON();
      tree.chats.find(row => row.id === id).archived = action === "archive";
      await route.fulfill({ json: tree });
    });
    await page.goto(fixture.url + "?setup=skip");
    const folder = page.locator('[data-folder="c:/work/archive plans"]');
    const rows = folder.locator(".chat-list-row");
    await expect(rows).toHaveCount(30, { timeout: 2000 });
    await expect(rows.first()).toHaveAttribute("data-session", "chat-29");
    await expect(rows.last()).toHaveAttribute("data-session", "chat-0");
    const change = await page.evaluate(async () => {
      const { reduce, store } = await import("/static/js/bus.js");
      const list = document.querySelector(".chat-list");
      const other = list.querySelector('[data-session="chat-50"]');
      list.scrollTop = 140;
      const scrollTop = list.scrollTop;
      const cursor = store.sessions["chat-28"].cursor;
      reduce({ type: "projection.patch", data: {
        session_id: "chat-28", schema_version: 1, previous_cursor: cursor,
        cursor: { ...cursor, offset: cursor.offset + 1 },
        operations: [{ op: "replace", path: "/run/status", value: "running" }],
      } });
      return { scrollTop, after: list.scrollTop, reused: list.querySelector('[data-session="chat-50"]') === other };
    });
    expect(change).toEqual({ scrollTop: 140, after: 140, reused: true });
    await expect(folder.locator('[data-session="chat-28"] .chat-list-working')).toBeVisible();
    const row = rows.first();
    await row.hover();
    await row.locator(".chat-list-more").click();
    await row.getByRole("button", { name: "Archive", exact: true }).click();
    await expect(rows).toHaveCount(29);
    await expect(page.getByRole("button", { name: "View all", exact: true })).toHaveCount(0);
    await page.locator(".chat-list-search").click();
    const window = page.locator(".chats-window");
    await expect(window.getByRole("button", { name: "Chats 50" })).toBeVisible();
    await window.getByRole("button", { name: "Archived 1" }).click();
    const archived = window.locator('[data-session="chat-29"]');
    await archived.hover();
    await archived.locator(".chats-window-more").click();
    await window.getByRole("button", { name: "Unarchive", exact: true }).click();
    await expect(rows).toHaveCount(30);
  } finally {
    await page.close();
    await fixture.close();
  }
});
