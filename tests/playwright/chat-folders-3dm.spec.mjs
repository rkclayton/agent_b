import { readFile } from "node:fs/promises";
import { fileURLToPath } from "node:url";
import { expect, test } from "@playwright/test";

const webRoot = fileURLToPath(new URL("../../web/", import.meta.url));
const index = await readFile(new URL("../../web/index.html", import.meta.url), "utf8");

test("each folder opens its own chat and New chat opens an own folder", async ({ page }, info) => {
  const requests = [];
  const connections = [{ id: "fixture", label: "Fixture connection", model: "fixture-model" }];
  const agents = [{ name: "agent_b", b: "fixture" }];
  const alpha = "C:/work/Alpha";
  const beta = "C:/work/Beta";
  const chosen = "C:/work/Chosen";
  const rejected = "C:/work/Unavailable";
  let pickedFolder = chosen;
  let pickerError = "";
  const defaultKey = "default";
  const sample = (id, label, folder, lastActivity, status = "idle") => ({
    id, label, role: "b", agent_id: "agent_b", connection_id: "fixture", runnable: true,
    workspace_dir: folder, scratch: !folder, last_activity: lastActivity,
    created_at: lastActivity, history_total: 1, messages: [], chat: [], timeline: [],
    run: { status, run_id: status === "running" ? "run-1" : "" },
  });
  const sessions = {
    alpha: sample("alpha", "Alpha work", alpha, "2026-01-02T12:00:00Z", "running"),
    own: sample("own", "Own notes", "", "2026-01-02T11:00:00Z"),
    beta: sample("beta", "Beta work", beta, "2026-01-02T10:00:00Z", "paused"),
  };
  const snapshot = () => ({
    sessions, connections, config: { agents, connections },
    connection_health: { fixture: { lamp: "ready", word: "ready" } },
    flow: { stages: [], edges: [] }, tools: [], plans: [], profiles: { active: "fixture", names: ["fixture"] }, build: {},
  });
  await page.addInitScript(({ state, alpha }) => {
    localStorage.setItem("agentb.chat-list", JSON.stringify({ width: 240, hidden: false }));
    localStorage.setItem("agentb.new-chat-folders", JSON.stringify([alpha]));
    sessionStorage.setItem("agentb.selection", JSON.stringify({ agent_id: "agent_b", session_id: "alpha", surface: { kind: "chat", key: "alpha" } }));
    class FixtureEvents {
      listeners = new Map();
      constructor() {
        setTimeout(() => {
          for (const listener of this.listeners.get("snapshot") || []) {
            listener({ data: JSON.stringify({ type: "snapshot", data: state }) });
          }
        }, 0);
      }
      addEventListener(type, listener) {
        this.listeners.set(type, [...(this.listeners.get(type) || []), listener]);
      }
      close() {}
    }
    globalThis.EventSource = FixtureEvents;
    globalThis.chrome = { webview: {} };
  }, { state: snapshot(), alpha });

  await page.route("**/*", async route => {
    const request = route.request();
    const { pathname } = new URL(request.url());
    if (pathname === "/chat") return route.fulfill({ contentType: "text/html", body: index });
    if (pathname === "/api/state") return route.fulfill({ json: snapshot() });
    if (pathname === "/api/chats/tree") {
      return route.fulfill({ json: { categories: [], chats: Object.values(sessions).map(chat => ({ id: chat.id })) } });
    }
    if (pathname === "/api/repositories") return route.fulfill({ json: [alpha, beta, chosen].map(repo => ({ repo })) });
    if (pathname === "/api/folder-picker") {
      if (pickerError) return route.fulfill({ status: 400, json: { error: pickerError } });
      return route.fulfill({ json: { path: pickedFolder } });
    }
    if (pathname === "/api/sessions" && request.method() === "POST") {
      const body = request.postDataJSON();
      requests.push(body);
      if (body.folder === rejected) return route.fulfill({ status: 400, json: { error: "Folder is unavailable" } });
      const id = `created-${requests.length}`;
      const chat = body.folder === chosen
        ? { ...sample(id, "New chat", chosen, ""), history_total: 0 }
        : sample(id, "New chat", body.folder || "", "2026-01-01T00:00:00Z");
      sessions[id] = chat;
      return route.fulfill({ status: 201, json: { session: chat } });
    }
    if (pathname.startsWith("/api/")) return route.fulfill({ json: {} });
    if (pathname.startsWith("/static/")) return route.fulfill({ path: webRoot + pathname.slice("/static/".length) });
    return route.abort();
  });
  await page.goto("http://localhost:59999/chat?setup=skip", { waitUntil: "domcontentloaded" });
  const folders = page.locator(".chat-list-group.recent .chat-list-folder");
  await expect(folders).toHaveCount(3);
  expect(await folders.evaluateAll(rows => rows.map(row => row.dataset.folder))).toEqual([alpha.toLowerCase(), defaultKey, beta.toLowerCase()]);
  await expect(page.locator('[data-session="alpha"] .chat-list-working > i')).toHaveCount(3);
  await expect(page.locator('[data-session="beta"] .chat-list-needs')).toHaveText("needs you");
  await expect(page.locator('[data-session="beta"] .chat-list-working')).toHaveCount(0);
  for (const width of [390, 1280]) {
    await page.setViewportSize({ width, height: 860 });
    const geometry = await folders.locator(":scope > summary").evaluateAll(headings => headings.map(heading => {
      const button = heading.querySelector(".chat-list-folder-new");
      const name = heading.querySelector(".chat-list-folder-name");
      return {
        visible: getComputedStyle(button).visibility === "visible" && button.getBoundingClientRect().width > 0,
        left: button.getBoundingClientRect().left,
        right: button.getBoundingClientRect().right,
        nameRight: name.getBoundingClientRect().right,
        textRight: name.getBoundingClientRect().right - parseFloat(getComputedStyle(name).paddingInlineEnd),
        rowRight: heading.getBoundingClientRect().right,
      };
    }));
    expect(geometry).toHaveLength(3);
    for (const row of geometry) {
      expect(row.visible).toBe(true);
      expect(row.left).toBeGreaterThanOrEqual(0);
      expect(row.right).toBeLessThanOrEqual(width + 1);
      expect(Math.abs(row.rowRight - row.nameRight)).toBeLessThanOrEqual(1);
      expect(row.textRight).toBeLessThanOrEqual(row.left + 1);
    }
    await page.screenshot({ path: info.outputPath(`folders-${width}.png`) });
  }

  const newIn = key => page.locator(`.chat-list-group.recent .chat-list-folder[data-folder="${key}"] > summary .chat-list-folder-new`);
  const open = async (button, n) => {
    await button.click();
    await expect.poll(() => requests.length).toBe(n);
    await expect(page.locator(`[data-session="created-${n}"].selected`)).toBeVisible();
  };
  await open(newIn(alpha.toLowerCase()), 1);
  const toolbarNewChat = page.locator(".chat-list-new");
  await expect(toolbarNewChat).toHaveAccessibleName("New chat");
  await open(toolbarNewChat, 2);
  await open(newIn(beta.toLowerCase()), 3);
  await open(newIn(defaultKey), 4);
  await page.locator(".chat-list-folder-picker").click();
  const choose = page.getByRole("button", { name: "Choose folder…", exact: true });
  await expect(choose.locator("..").getByRole("button")).toHaveCount(1);
  await open(choose, 5);
  const chosenFolder = folders.filter({ has: page.locator(".chat-list-folder-name", { hasText: "Chosen" }) });
  await expect(chosenFolder.locator('[data-session="created-5"].selected')).toBeVisible();
  await page.screenshot({ path: info.outputPath("chosen-empty-folder-1280.png") });
  await page.locator('.chat-list-group.recent [data-session="alpha"] .chat-list-name').click();
  await expect(chosenFolder).toHaveCount(0);
  expect(requests.map(request => request.folder || "")).toEqual([alpha, "", beta, "", chosen]);
  expect(requests.every(request => request.connection_id === undefined)).toBe(true);
  pickedFolder = rejected;
  await page.locator(".chat-list-folder-picker").click();
  await choose.click();
  await expect(page.locator(".chat-list-delete-result")).toHaveText("Folder is unavailable");
  await expect(folders.filter({ hasText: "Unavailable" })).toHaveCount(0);
  pickerError = "Windows could not open the folder dialog";
  await page.locator(".chat-list-folder-picker").click();
  await choose.click();
  await expect(page.locator(".chat-list-delete-result")).toHaveText(pickerError);
  pickerError = "";
  pickedFolder = "";
  await page.locator(".chat-list-folder-picker").click();
  const response = page.waitForResponse(result => result.url().endsWith("/api/folder-picker"));
  await choose.click();
  expect((await response).ok()).toBe(true);
  await expect(page.locator(".chat-list-delete-result")).toHaveCount(0);
  expect(requests).toHaveLength(6);
});
