import { mkdir, readFile } from "node:fs/promises";
import { fileURLToPath } from "node:url";
import { expect, test } from "@playwright/test";

const web = new URL("../../web/", import.meta.url);
const html = await readFile(new URL("index.html", web), "utf8");
const evidence = "logs/evidence/rel-1.62.346";

async function setup(page, sessions, respond, hideList = false) {
  const state = (rows = sessions) => ({
    sessions: rows, connections: [], config: { agents: [{ name: "agent_b" }] },
  });
  await page.addInitScript(({ initial, hideList }) => {
    if (hideList) localStorage.setItem("agentb.chat-list", '{"hidden":true}');
    class FixtureEvents {
      handlers = new Map();
      constructor() {
        globalThis.fixtureEvent = (type, data) => this.handlers.get(type)?.({ data: JSON.stringify({ type, data }) });
        setTimeout(() => globalThis.fixtureEvent("snapshot", initial));
      }
      addEventListener(type, handler) { this.handlers.set(type, handler); }
      close() {}
    }
    globalThis.EventSource = FixtureEvents;
    globalThis.chrome = { webview: {} };
  }, { initial: state(), hideList });
  await page.route("**/*", async route => {
    const url = new URL(route.request().url());
    const json = value => route.fulfill({ json: value });
    if (url.pathname === "/chat") return route.fulfill({ contentType: "text/html", body: html });
    if (url.pathname === "/api/chats/tree") return json({ chats: Object.values(sessions).map(chat => ({ id: chat.id, name: chat.label, last_activity: chat.last_activity })) });
    if (url.pathname.startsWith("/api/")) return json(await respond(url, route.request(), state) ?? {});
    return route.fulfill({ path: fileURLToPath(new URL(url.pathname.replace(/^\/static\//, ""), web)) });
  });
  await page.goto("http://localhost:59999/chat?setup=skip&session=chat-0", { waitUntil: "domcontentloaded" });
  return (type, data) => page.evaluate(({ type, data }) => globalThis.fixtureEvent(type, data), { type, data });
}

function chat(index, rows = []) {
  return {
    id: `chat-${index}`, label: `Chat ${index}`, role: "b", runnable: true,
    last_activity: new Date(Date.UTC(2026, 0, 20, 0, -index)).toISOString(),
    chat: rows, messages: [], run: { status: "idle" },
  };
}

test("The folder list and Chats window keep running chat identity across older responses", async ({ page }) => {
  const sessions = Object.fromEntries(Array.from({ length: 25 }, (_, index) => [`chat-${index}`, chat(index)]));
  const running = sessions["chat-24"];
  Object.assign(running, { chat: null, messages: null, history_total: 1, run: { status: "running", run_id: "fixture-run" } });
  sessions["chat-2"].closed = true;
  const waiting = Promise.withResolvers();
  const reopen = Promise.withResolvers();
  const requests = [];
  const emit = await setup(page, sessions, async (url, _request, state) => {
    if (url.pathname === "/api/sessions/chat-2/reopen") {
      requests.push("reopen");
      await reopen.promise;
      sessions["chat-2"].closed = false;
    }
    if (url.pathname !== "/api/state") return;
    const selected = url.searchParams.get("session");
    if (selected === running.id) {
      requests.push("history");
      await waiting.promise;
      return state({ ...sessions, [running.id]: {
        ...running, messages: [], chat: [{ type: "user", key: "running", text: "Same retained run" }], history_end: 1,
      } });
    }
    return state();
  });
  const recent = id => page.locator(`.chat-list-row[data-session="${id}"] .chat-list-name`);
  const selected = id => expect(page.locator(".chat-list-row.selected")).toHaveAttribute("data-session", id);
  const order = () => page.locator(".chat-list-row").evaluateAll(rows => rows.map(row => row.dataset.session));
  await expect(recent(running.id)).toBeVisible();
  const initial = await order();
  await recent(running.id).click();
  await expect.poll(() => requests).toContain("history");
  await recent("chat-1").click();
  await selected("chat-1");
  await page.getByRole("button", { name: "Search chats", exact: true }).click();
  await page.locator('.chats-window-row[data-session="chat-2"]').getByRole("button", { name: "Chat 2", exact: true }).click();
  await expect.poll(() => requests).toContain("reopen");
  await recent(running.id).click();
  await selected(running.id);
  waiting.resolve();
  await expect(page.locator("#chat-log")).toContainText("Same retained run");
  reopen.resolve();
  await expect.poll(() => page.evaluate(async () => (await import("/static/js/bus.js")).store.sessions["chat-2"].closed)).toBe(false);
  await selected(running.id);
  const partial = structuredClone(sessions);
  delete partial["chat-1"].last_activity;
  await emit("snapshot", { incremental: true, sessions: partial });
  await selected(running.id);
  expect(await order()).toEqual(initial);
  await expect(page.locator("#chat-log")).toContainText("Same retained run");
  await emit("chat.list.patch", { operation: "activity", session_id: running.id, last_activity: "2026-02-01T00:00:00Z" });
  await expect(page.locator(".chat-list-row").first()).toHaveAttribute("data-session", running.id);
  await mkdir(evidence, { recursive: true });
  await page.getByRole("button", { name: "Search chats", exact: true }).click();
  await expect(page.locator(".chats-window-row").first()).toHaveAttribute("data-session", running.id);
  for (const [width, height] of [[304, 254], [1280, 860], [1920, 1080]]) {
    await page.setViewportSize({ width, height });
    await page.screenshot({ path: `${evidence}/recent-${width}.png` });
  }
});
