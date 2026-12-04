import { readFile, writeFile } from "node:fs/promises";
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
    const trigger = app.row(0).getByRole("button", { name: "Chat 0 menu" });
    await trigger.click();
    const menu = app.row(0).locator(".chat-list-row-menu");
    const anchor = await trigger.boundingBox(), popup = await menu.boundingBox();
    expect(Math.abs(popup.x + popup.width - anchor.x - anchor.width)).toBeLessThanOrEqual(2);
    expect(popup.y).toBeGreaterThanOrEqual(0);
    expect(popup.y + popup.height).toBeLessThanOrEqual(height);
    await page.screenshot({ path: test.info().outputPath(`view-all-menu-${width}x${height}.png`) });
    await page.keyboard.press("Escape");
    await expect(trigger).toBeFocused();
  }
});

test("two busy chats retain turn activity and compaction position across a replay", async ({ page }) => {
  const app = await fixture(page);
  const ids = ["chat-0", "chat-1"], patches = [], prepared = {}, navigation = [];
  const log = page.locator("#chat-log");
  for (const id of ids) {
    const session = app.sessions[id];
    session.cursor = { generation: `${id}.jsonl`, offset: 1 };
    prepared[id] = structuredClone(session);
  }
  await app.update();
  const append = async (id, entry, run = null) => {
    const session = app.sessions[id];
    const cursor = { ...session.cursor, offset: session.cursor.offset + 1 };
    const operations = [{ op: "append", path: "/chat", value: entry }];
    if (run) operations.push({ op: "set", path: "/run", value: run });
    const patch = { schema_version: 1, session_id: id, previous_cursor: session.cursor, cursor, operations };
    patches.push(patch);
    session.cursor = cursor;
    session.chat.push(entry);
    if (run) session.run = run;
    await app.push("projection.patch", patch);
    return patch;
  };
  const open = async (index) => {
    await app.open();
    const button = app.row(index).getByRole("button", { name: `Chat ${index}`, exact: true });
    await button.evaluate((node, id) => {
      node.addEventListener("click", () => {
        const start = performance.now();
        window.fixtureNavigation = new Promise(resolve => {
          let firstSelection;
          const sample = (at) => {
            const elapsed = at - start;
            const selection = JSON.parse(sessionStorage.getItem("agentb.selection"));
            if (selection.session_id === id && firstSelection === undefined) firstSelection = elapsed;
            if (document.querySelector(`[data-entry-key="${id}-user-1"]`) || elapsed > 1000) resolve({ firstSelection, firstContent: elapsed });
            else requestAnimationFrame(sample);
          };
          requestAnimationFrame(sample);
        });
      }, { once: true, capture: true });
    }, ids[index]);
    await button.click();
    const timing = await page.evaluate(() => window.fixtureNavigation);
    expect(timing.firstSelection).toBeLessThan(100);
    expect(timing.firstContent).toBeLessThan(1000);
    navigation.push({ id: ids[index], ...timing });
  };
  for (const turn of [1, 2]) {
    const run = id => `${id}-run-${turn}`;
    for (const id of ids) await append(id, { type: "user", key: `${id}-user-${turn}`, text: `${id} task ${turn}` }, { status: "running", run_id: run(id) });
    for (let index = 0; index < 53; index++) {
      for (const id of ids) {
        const key = `${run(id)}-tool-${index}`;
        await append(id, { type: "tool", key, callID: key, run_id: run(id), name: "read_file", args: { path: `${key}.txt` }, result: { ok: true, ms: 10 } });
        if (turn === 1 && index === 25) {
          const data = { kind: "fresh", before: 24000, after: id === ids[0] ? 6000 : 24000,
            ...(id === ids[1] ? { fallback_reason: "refusal" } : {}) };
          const patch = await append(id, { type: "notice", key: `${id}-compaction`, run_id: run(id), event: { type: "compaction", data } });
          await app.push("projection.patch", patch);
        }
      }
      if (turn === 1 && index === 26) {
        await open(1);
        await expect(log).toContainText("chat-1 task 1");
        await expect(log).toContainText("summary refused · 24000 → 24000 tokens");
        await expect(log).not.toContainText("chat-0 task 1");
      }
    }
    for (const id of ids) await append(id, { type: "agent", key: `${run(id)}-answer`, run_id: run(id), text: `${id} answer ${turn}`, done: true }, { status: "idle" });
  }
  await app.push("projection.patch", patches[0]);
  const rootKeys = () => log.locator(":scope > [data-entry-key]").evaluateAll(nodes => nodes.map(node => node.dataset.entryKey));
  const expected = id => [`${id}-user-1`, `response:run:${id}-run-1`, `${id}-compaction`, `response:run:${id}-run-1:${id}-compaction`, `${id}-user-2`, `response:run:${id}-run-2`];
  for (const index of [1, 0]) {
    const id = ids[index];
    if (index === 0) await open(index);
    await expect.poll(rootKeys).toEqual(expected(id));
    const summaries = log.locator(".chat-work-summary-toggle");
    await expect(summaries).toHaveCount(3);
    for (const [position, steps] of [26, 27, 53].entries()) await expect(summaries.nth(position)).toContainText(`read ${steps} files`);
    await summaries.last().click();
    await expect(summaries.last()).toHaveAttribute("aria-expanded", "true");
    await app.update();
    await expect.poll(rootKeys).toEqual(expected(id));
    await expect(summaries.last()).toHaveAttribute("aria-expanded", "true");
  }
  const replay = { initial: prepared, patches, reopened: Object.fromEntries(ids.map(id => [id, app.sessions[id]])), expected: Object.fromEntries(ids.map(id => [id, expected(id)])), navigation };
  await writeFile(test.info().outputPath("paired-chat-replay.json"), JSON.stringify(replay));
});
