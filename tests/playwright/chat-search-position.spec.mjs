import { readFile } from "node:fs/promises";
import { createServer } from "node:http";
import { fileURLToPath } from "node:url";
import { expect, test } from "@playwright/test";

const web = new URL("../../web/", import.meta.url);
const html = await readFile(new URL("index.html", web), "utf8");

async function fixture(page, origin = "http://localhost:59999") {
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
  await page.goto(`${origin}/chat?setup=skip&session=chat-0`, { waitUntil: "domcontentloaded" });
  const push = async (type, data) => page.evaluate(({ type, data }) => window.fixtureEvent(type, { type, data }), { type, data });
  await expect(page.getByRole("button", { name: "Search chats", exact: true })).toBeVisible();
  const win = page.locator(".chats-window");
  return {
    win, search: win.getByRole("searchbox"), list: win.locator(".chats-window-list"),
    row: id => win.locator(`.chats-window-row[data-session="chat-${id}"]`),
    open: () => page.getByRole("button", { name: "Search chats", exact: true }).click(),
    update: () => push("snapshot", snapshot()), push, sessions,
  };
}

test("The Chats window selects by chat identity across reorder and resets missing anchors", async ({ page }) => {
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

test("Ctrl+K preserves the search, selection and scroll of an open Chats window", async ({ page }) => {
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

test("The Chats window stays within its layout at the three standard sizes", async ({ page }) => {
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

test("recorded sources and declared outputs stay with their reply after reopening", async ({ page }) => {
  const report = createServer((request, response) => {
    if (!request.url.startsWith("/api/files/report.xlsx?")) { response.writeHead(404).end(); return; }
    response.writeHead(200, { "Content-Type": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", "Content-Length": 16 });
    response.end(request.method === "HEAD" ? undefined : "Fixture workbook");
  });
  await new Promise(resolve => report.listen(0, "127.0.0.1", resolve));
  const app = await fixture(page, `http://127.0.0.1:${report.address().port}`);
  page.once("close", () => report.close());
  const id = "chat-0", run_id = "research-run";
  const log = page.locator("#chat-log");
  const result = (key, name, args, metadata) => ({ type: "tool", key, callID: key, name, run_id, args, result: { ok: true, ...metadata } });
  const contents = "First line\nRecorded evidence\nLast line\n";
  await page.route("**/api/files/notes.txt?*", route => route.fulfill({ contentType: "text/plain", body: contents }));
  await page.route("**/api/files/report.xlsx?*", route => route.continue());
  app.sessions[id].chat = [
    { type: "user", key: "research-task", text: "Find evidence" },
    result("fetch-one", "fetch_url", { url: "https://first.example.test/start" }, { url: "https://first.example.test/start", final_url: "https://first.example.test/final", status: 200 }),
    result("fetch-two", "fetch_url", { url: "https://second.example.test/page" }, { url: "https://second.example.test/page", status: 200 }),
    result("read-notes", "read_file", { path: "notes.txt" }, {}),
    result("write-report", "shell", { deliverables: ["report.xlsx", "intermediate.txt"] }, { files: [{ path: "report.xlsx", bytes: 16 }] }),
    result("repeat-report", "run_script", { deliverables: ["report.xlsx"] }, { files: [{ path: "report.xlsx", bytes: 16 }] }),
    { type: "agent", key: "research-answer", run_id, done: true, text: "Two findings [1] and [2], plus notes [3]. Unverified [4].\n\n[1] First source — https://first.example.test/start\n[2] Second source — https://second.example.test/page\n[3] Notebook — notes.txt#L2\n[4] Unknown — https://unknown.example.test/page" },
    { type: "user", key: "plain-task", text: "Another question" },
    { type: "agent", key: "plain-answer", run_id: "plain-run", done: true, text: "Plain words [1].\n\n[1] Do not reuse — https://first.example.test/start" },
  ];
  await app.update();
  const answer = log.locator('[data-entry-key="research-answer"]');
  const firstCard = log.locator('#chat-source-research-answer-1');
  const secondCard = log.locator('#chat-source-research-answer-2');
  const first = firstCard.locator('a');
  const second = secondCard.locator('a');
  await answer.getByRole("link", {name:"[1]",exact:true}).click();
  await expect(firstCard).toHaveAttribute("open","");
  await expect(first).toHaveAttribute("href", "https://first.example.test/final");
  await secondCard.locator('summary').click();
  await expect(second).toHaveAttribute("href", "https://second.example.test/page");
  await page.context().route("https://second.example.test/page", route => route.fulfill({ contentType: "text/plain", body: "Second page fixture" }));
  const popup = page.waitForEvent("popup");
  await second.click();
  const opened = await popup;
  await expect(opened.locator("body")).toContainText("Second page fixture");
  await opened.close();
  await expect(log.locator("#chat-source-research-answer-4")).toContainText("Link, not read");
  const localCard = log.locator('#chat-source-research-answer-3');
  await localCard.locator("summary").click();
  const local = localCard.locator("a");
  await local.focus();
  await page.keyboard.press("Enter");
  const preview = page.getByRole("dialog", { name: "notes.txt" });
  await expect(preview.locator("mark")).toContainText("2  Recorded evidence");
  await page.keyboard.press("Escape");
  await expect(local).toBeFocused();
  const file = log.locator('.chat-delivered-files [download="report.xlsx"]');
  await expect(file).toHaveCount(1);
  const downloading = page.waitForEvent("download");
  await file.click();
  const download = await downloading;
  expect(download.suggestedFilename()).toBe("report.xlsx");
  expect(await readFile(await download.path(), "utf8")).toBe("Fixture workbook");
  await expect(log).not.toContainText("intermediate.txt");
  await expect(log.locator("#chat-source-plain-answer-1")).toContainText("Link, not read");
  await app.open();
  await app.row(1).getByRole("button", { name: "Chat 1", exact: true }).click();
  await expect(first).toHaveCount(0);
  await app.open();
  await app.row(0).getByRole("button", { name: "Chat 0", exact: true }).click();
  await expect(first).toHaveAttribute("href", "https://first.example.test/final");
  for (const [width, height] of [[304, 254], [1280, 860], [1920, 1080]]) {
    await page.setViewportSize({ width, height });
    await page.evaluate(visible => {
      const panel = document.querySelector(".chat-list-panel"), handle = document.querySelector(".chat-list-handle");
      panel.hidden = !visible;
      handle.hidden = visible;
      document.body.classList.toggle("chat-list-visible", visible);
      document.body.classList.toggle("chat-list-hidden", !visible);
    }, width > 360);
    if (await secondCard.getAttribute("open") === null) await secondCard.locator("summary").click();
    await second.scrollIntoViewIfNeeded();
    const box = await second.boundingBox();
    expect(box.x + box.width).toBeLessThanOrEqual(width);
    await page.screenshot({ path: test.info().outputPath(`research-and-deliverables-${width}x${height}.png`) });
  }
});

test("the chat backdrop continues around the composer and its controls", async ({ page }) => {
  const app = await fixture(page);
  const log = page.locator("#chat-log"), input = page.locator(".chat-input-wrap");
  const jump = page.getByRole("button", { name: "Jump to latest" });
  const folder = page.getByRole("button", { name: /^Folder:/ });
  const agent = page.locator("#chat-agent-choice");
  const capture = async name => {
    const points = await page.evaluate(() => {
      const pane = document.querySelector("#chat-log").getBoundingClientRect();
      const box = document.querySelector(".chat-input-wrap").getBoundingClientRect();
      const footer = document.querySelector(".chat-folder-choices").getBoundingClientRect();
      const left = Math.floor((pane.left + box.left) / 2);
      const right = Math.floor((box.right + pane.right) / 2);
      const above = Math.floor(Math.min(pane.bottom, box.top) - 18);
      const middle = Math.floor((box.top + box.bottom) / 2);
      const below = Math.floor((footer.top + footer.bottom) / 2);
      return [[left, above], [right, above], [left, middle], [right, middle], [left, below], [right, below],
        [Math.floor(footer.left + footer.width / 2 + 20), below], [Math.floor(box.left + box.width / 2), middle]];
    });
    await page.screenshot({ path: test.info().outputPath(`${name}.png`), animations: "disabled" });
    const flat = await page.screenshot({ style: "body { --etch-fade: 0 !important; }" });
    const colors = await page.evaluate(async ({ bytes, points }) => {
      const picture = new Image();
      picture.src = `data:image/png;base64,${bytes}`;
      await picture.decode();
      const canvas = document.createElement("canvas");
      canvas.width = picture.width;
      canvas.height = picture.height;
      const context = canvas.getContext("2d");
      context.drawImage(picture, 0, 0);
      return points.map(([x, y]) => [...context.getImageData(x, y, 1, 1).data].slice(0, 3));
    }, { bytes: flat.toString("base64"), points });
    console.log("chat surface", { name, colors });
    expect.soft(colors.slice(0, -1)).toEqual(Array.from({ length: 7 }, () => [8, 10, 13]));
    expect.soft(colors.at(-1)).toEqual([21, 24, 28]);
  };

  const entries = Array.from({ length: 40 }, (_, index) => ({ key: `backdrop-${index}`, type: "user", text: `Retained message ${index + 1}` }));
  for (const [width, height, handle, delta] of [[304, 254, ".chat-list-resize", -240], [1280, 860, ".chat-list-handle", 240], [1920, 1080, ".chat-list-resize", 80]]) {
    await page.setViewportSize({ width, height });
    if (width === 304 || width === 1280) {
      await page.locator(handle).press("Enter");
    } else {
      const edge = await page.locator(handle).boundingBox();
      const x = edge.x + edge.width / 2, y = edge.y + edge.height / 2;
      await page.mouse.move(x, y);
      await page.mouse.down();
      await page.mouse.move(Math.max(0,x+delta),y,{steps:5});
      await page.mouse.up();
    }
    app.sessions["chat-0"].chat = [];
    await app.update();
    await expect(input).toBeVisible();
    await expect(page.locator("body")).toHaveClass(/chat-start/);
    await expect(jump).toBeHidden();
    await capture(`empty-${width}`);
    app.sessions["chat-0"].chat = entries;
    await app.update();
    await expect(log.getByText("Retained message 40", { exact: true })).toBeVisible();
    await expect(jump).toBeHidden();
    await capture(`populated-${width}`);
    await log.hover();
    await page.mouse.wheel(0, -240);
    await expect(jump).toBeVisible();
    await capture(`scrollback-${width}`);
    await jump.click();
    await expect(jump).toBeHidden();
    for (const control of [folder, agent]) {
      await expect(control).toBeVisible();
      await page.keyboard.press("Tab");
      await control.focus();
      await expect(control).toBeFocused();
      expect(await control.evaluate(node => getComputedStyle(node).outlineStyle)).toBe("solid");
      await control.click();
      await expect(control).toHaveAttribute("aria-expanded", "true");
      await page.keyboard.press("Escape");
      await expect(control).toHaveAttribute("aria-expanded", "false");
    }
  }
});
