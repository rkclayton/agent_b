import { readFile } from "node:fs/promises";
import { fileURLToPath } from "node:url";
import { expect, test } from "@playwright/test";

const web = new URL("../../web/", import.meta.url);
const html = await readFile(new URL("index.html", web), "utf8");

async function fixture(page) {
  const start = Date.UTC(2026, 0, 15);
  const sessions = Object.fromEntries(Array.from({ length: 65 }, (_, index) => {
    const id = `chat-${index}`, at = new Date(start - index * 60000).toISOString();
    return [id, { id, label: `Chat ${index}`, created_at: at, last_activity: at, role: "b",
      runnable: true, chat: [], messages: [], run: { status: "idle" } }];
  }));
  const rows = Array.from({ length: 120 }, (_, index) => ({
    key: `message:row-${index}`, type: "user", text: index === 26 || index === 102 ? "Identical phrase" : `Retained entry ${index}`,
  }));
  Object.assign(sessions["chat-5"], { history_start: 70, history_end: 120, history_total: 120, chat: rows.slice(70) });
  const snapshot = () => ({ sessions, connections: [], config: { agents: [{ name: "agent_b" }] } });
  await page.addInitScript(({ data }) => {
    class Events {
      listeners = new Map();
      constructor() {
        window.fixtureEvent = (type, event) => this.listeners.get(type)?.({ data: JSON.stringify(event) });
        setTimeout(() => window.fixtureEvent("snapshot", { type: "snapshot", data }));
      }
      addEventListener(type, handler) { this.listeners.set(type, handler); }
      close() {}
    }
    globalThis.EventSource = Events;
    globalThis.chrome = { webview: {} };
    sessionStorage.setItem("agentb.selection", JSON.stringify({ agent_id: "agent_b", session_id: "chat-0" }));
  }, { data: snapshot() });
  const tree = () => ({ folders: ["Work"], chats: Object.values(sessions).map(chat => ({ id: chat.id, name: chat.label, last_activity: chat.last_activity })) });
  await page.route("**/*", async route => {
    const url = new URL(route.request().url());
    const json = value => route.fulfill({ json: value });
    if (url.pathname === "/chat") return route.fulfill({ contentType: "text/html", body: html });
    if (url.pathname === "/api/state") return json(snapshot());
    if (url.pathname === "/api/chats/tree") return json(tree());
    if (url.pathname === "/api/chats/search") return json({ matches: url.searchParams.get("q") === "Identical"
      ? [{ id: "chat-5", line: "Identical phrase", message_id: "row-26", entry_key: "message:row-26" }] : [] });
    if (url.pathname === "/api/sessions/chat-5/history") {
      const before = url.searchParams.has("entry_key") ? 50 : Number(url.searchParams.get("before") || rows.length);
      const start = Math.max(0, before - 50);
      return json({ start, before, total: rows.length, chat: rows.slice(start, before) });
    }
    if (url.pathname.startsWith("/api/")) return json({});
    return route.fulfill({ path: fileURLToPath(new URL(url.pathname.replace(/^\/static\//, ""), web)) });
  });
  await page.goto("http://localhost:59999/chat?setup=skip&session=chat-0", { waitUntil: "domcontentloaded" });
  const push = async (type, data) => page.evaluate(({ type, data }) => window.fixtureEvent(type, { type, data }), { type, data });
  await expect(page.getByRole("button", { name: "View all", exact: true })).toBeVisible();
  const win = page.locator(".chats-window");
  return {
    win, search: win.getByRole("searchbox"), list: win.locator(".chats-window-list"),
    row: id => win.locator(`.chats-window-row[data-session="chat-${id}"]`),
    open: () => page.getByRole("button", { name: "View all", exact: true }).click(),
    update: () => push("snapshot", snapshot()), push, sessions,
  };
}

test("View all keeps a visible row menu through scrolling and refresh", async ({ page }) => {
  const app = await fixture(page);
  await app.open();
  await app.row(5).getByRole("button", { name: "Chat 5 menu" }).click();
  await page.keyboard.press("ArrowDown");
  const pin = app.row(5).getByRole("button", { name: "Pin", exact: true });
  await expect(pin).toBeFocused();
  await app.list.evaluate(list => { list.scrollTop = 60; });
  app.sessions["chat-35"].label = "Updated chat";
  await app.update();
  await expect(pin).toBeFocused();
  expect(await app.list.evaluate(list => list.scrollTop)).toBe(60);
  await app.list.evaluate(list => { list.scrollTop = 420; });
  await expect(pin).toBeHidden();
  await expect(app.search).toBeFocused();
});

test("View all selects by chat identity across reorder and resets missing anchors", async ({ page }) => {
  const app = await fixture(page);
  await app.open();
  await app.row(2).getByRole("checkbox").check();
  await page.keyboard.press("Escape");
  await app.open();
  await app.row(5).getByRole("checkbox").click({ modifiers: ["Shift"] });
  await expect(app.win.getByText("1 selected")).toBeVisible();
  app.sessions["chat-5"].last_activity = "2026-02-01T00:00:00Z";
  await app.update();
  await expect(app.win.locator(".chats-window-row").first()).toHaveAttribute("data-session", "chat-5");
  await app.row(2).getByRole("checkbox").click({ modifiers: ["Shift"] });
  await expect(app.row(0).getByRole("checkbox")).toBeChecked();
  await expect(app.row(6).getByRole("checkbox")).not.toBeChecked();
  delete app.sessions["chat-2"];
  await app.update();
  await app.push("chat.list.patch", { operation: "delete" });
  await expect(app.row(2)).toHaveCount(0);
  await app.row(8).getByRole("checkbox").click({ modifiers: ["Shift"] });
  await expect(app.row(7).getByRole("checkbox")).not.toBeChecked();
  await app.search.fill("Chat 1");
  await app.row(10).getByRole("checkbox").click({ modifiers: ["Shift"] });
  await expect(app.win.getByText("1 selected")).toBeVisible();
});

test("In messages lands on the older matching entry and holds its position", async ({ page }) => {
  const app = await fixture(page);
  await app.open();
  await app.search.fill("Identical");
  await app.win.getByRole("button", { name: /Identical phrase/ }).click();
  const target = page.locator('[data-entry-key="message:row-26"]');
  await expect(target).toHaveAttribute("data-search-hit", "");
  const start = (await target.boundingBox()).y;
  await app.push("projection.patch", { schema_version: 1, session_id: "chat-5", transient: true,
    operations: [{ op: "append", path: "/chat", value: { key: "message:live", type: "user", text: "New activity" } }] });
  await expect.poll(async () => (await target.boundingBox()).y).toBe(start);
  await expect(page.locator("#chat-jump")).toBeVisible();
  await expect(target).not.toHaveAttribute("data-search-hit", "", { timeout: 4500 });
});

test("Ctrl+K preserves the search, selection and scroll of an open View all", async ({ page }) => {
  const app = await fixture(page);
  await page.keyboard.press("Control+k");
  await app.search.fill("Chat");
  await app.row(12).getByRole("checkbox").check();
  await app.list.evaluate(list => { list.scrollTop = 150; });
  await page.keyboard.press("Control+k");
  await expect(app.search).toBeFocused();
  await expect(app.search).toHaveValue("Chat");
  await expect(app.win.getByText("1 selected")).toBeVisible();
  expect(await app.list.evaluate(list => list.scrollTop)).toBe(150);
});

test("Escape from a row menu over Settings closes one layer and returns focus", async ({ page }) => {
  const app = await fixture(page);
  await page.getByRole("button", { name: "Chat menu" }).click();
  await page.getByRole("button", { name: "Settings", exact: true }).click();
  const settingsOpener = page.locator(".settings-nav button.selected");
  await expect(settingsOpener).toBeFocused();
  await page.keyboard.press("Control+k");
  await expect(app.search).toBeFocused();
  const more = app.row(0).getByRole("button", { name: "Chat 0 menu" });
  await more.focus();
  await page.keyboard.press("Enter");
  await page.keyboard.press("ArrowDown");
  await expect(app.row(0).getByRole("button", { name: "Pin", exact: true })).toBeFocused();
  await page.keyboard.press("Escape");
  await expect(more).toBeFocused();
  await page.keyboard.press("Escape");
  await expect(app.win).toBeHidden();
  await expect(settingsOpener).toBeFocused();
  await page.keyboard.press("Escape");
  await expect(settingsOpener).toBeHidden();
  await app.open();
  await expect(app.search).toBeFocused();
});

test("View all stays within its layout at the three standard sizes", async ({ page }) => {
  const app = await fixture(page);
  await app.open();
  for (const [width, height] of [[304, 254], [1280, 860], [1920, 1080]]) {
    await page.setViewportSize({ width, height });
    await expect(app.row(0)).toBeVisible();
    await expect.poll(() => app.list.evaluate(list =>
      list.querySelectorAll(".chats-window-row").length >= Math.ceil(list.clientHeight / 28))).toBe(true);
    const measured = await app.win.evaluate(sheet => {
      const box = sheet.getBoundingClientRect();
      const search = sheet.querySelector(".chats-window-search").getBoundingClientRect();
      const head = sheet.querySelector(".chats-window-table-head").getBoundingClientRect();
      const list = sheet.querySelector(".chats-window-list");
      const rows = list.querySelectorAll(".chats-window-row");
      const first = rows[0].getBoundingClientRect();
      const next = rows[1].getBoundingClientRect();
      return { left: box.left, top: box.top, right: box.right, bottom: box.bottom,
        rowHeight: first.height, gap: next.top - first.bottom, searchBelowTop: search.top >= box.top,
        rowBelowHead: first.top >= head.bottom, listHeight: list.clientHeight, widthFits: list.scrollWidth <= list.clientWidth + 1 };
    });
    expect(measured).toMatchObject({ rowHeight: 28, gap: 0, searchBelowTop: true, rowBelowHead: true, widthFits: true });
    expect(measured.left).toBeGreaterThanOrEqual(0);
    expect(measured.top).toBeGreaterThanOrEqual(0);
    expect(measured.right).toBeLessThanOrEqual(width);
    expect(measured.bottom).toBeLessThanOrEqual(height);
    expect(measured.listHeight).toBeGreaterThan(28);
    await page.screenshot({ path: test.info().outputPath(`view-all-${width}x${height}.png`) });
  }
});
