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
  const empty = "C:/work/Empty";
  const missing = "D:/offline/Missing";
  let pickedFolder = chosen;
  let pickerError = "";
  const defaultKey = "default";
  const headingKey = path => path.toLowerCase();
  const headings = new Map([alpha, beta, empty, missing].map(path => [headingKey(path), { key: headingKey(path), path }]));
  const registered = new Map([alpha, beta].map(path => [headingKey(path), { key: headingKey(path), path }]));
  headings.get(headingKey(missing)).issue = "The drive is unavailable.";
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
  const tree = () => ({
    workspace_headings: [...headings.values()],
    categories: [{ id: "legacy", name: "Legacy category" }, { id: "pinned", name: "Pinned" }],
    chats: Object.values(sessions).map(chat => ({ id: chat.id, categories: chat.id === "alpha" ? ["legacy", "pinned"] : [] })),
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
      if (request.method() === "POST") {
        const body = request.postDataJSON();
        const target = headings.get(body.workspace) || registered.get(body.workspace);
        if (body.action === "workspace-heading-remember") {
          const path = sessions[body.id].workspace_dir;
          headings.set(headingKey(path), { key: headingKey(path), path });
        }
        if (body.action === "workspace-heading-remove") headings.delete(body.workspace);
        if (body.action === "workspace-move-preview") {
          if (sessions[body.id].run.status === "running") return route.fulfill({ json: { issue: "Wait for this chat's run to finish." } });
          return route.fulfill({ json: { name: sessions[body.id].label, from: "Default", from_default: sessions[body.id].scratch, to: target.path, count: 1, bytes: 12, preview: [{ from: "notes.txt" }], token: "move" } });
        }
        if (body.action === "workspace-move" || body.action === "workspace-bind") {
          sessions[body.id].workspace_dir = target?.path || "";
          sessions[body.id].scratch = !target;
          if (target) headings.set(target.key, target);
          return route.fulfill({ json: {} });
        }
      }
      return route.fulfill({ json: tree() });
    }
    if (pathname === "/api/repositories") {
      if (request.method() === "GET") return route.fulfill({ json: [...registered.values()].map(({ path: repo }) => ({ repo })) });
      const { path } = request.postDataJSON();
      if (path === rejected) return route.fulfill({ status: 400, json: { error: "Folder is unavailable" } });
      registered.set(headingKey(path), { key: headingKey(path), path });
      return route.fulfill({ json: { repo: path } });
    }
    if (pathname === "/api/folder-picker") {
      if (pickerError) return route.fulfill({ status: 400, json: { error: pickerError } });
      return route.fulfill({ json: { path: pickedFolder } });
    }
    if (pathname === "/api/sessions" && request.method() === "POST") {
      const body = request.postDataJSON();
      requests.push(body);
      if (body.folder === rejected) return route.fulfill({ status: 400, json: { error: "Folder is unavailable" } });
      const id = `created-${requests.length}`;
      const chat = { ...sample(id, "New chat", body.folder || "", ""), history_total: 0 };
      sessions[id] = chat;
      return route.fulfill({ status: 201, json: { session: chat } });
    }
    if (pathname.startsWith("/api/")) return route.fulfill({ json: {} });
    if (pathname.startsWith("/static/")) return route.fulfill({ path: webRoot + pathname.slice("/static/".length) });
    return route.abort();
  });
  await page.goto("http://localhost:59999/chat?setup=skip", { waitUntil: "domcontentloaded" });
  const folderLine = page.locator(".chat-folder-fixed");
  const folderMenu = page.locator(".chat-folder-menu");
  await expect(folderLine).toHaveAccessibleName("Folder: Alpha");
  await folderLine.press("Enter");
  await expect(folderMenu.getByRole("button", { name: /Beta/ })).toBeVisible();
  await expect(folderMenu.getByRole("button", { name: /Legacy category/ })).toHaveCount(0);
  await page.keyboard.press("Escape");
  const folders = page.locator(".chat-list > .chat-list-folder");
  await expect(folders).toHaveCount(5);
  expect(await folders.evaluateAll(rows => rows.map(row => row.dataset.folder))).toEqual([defaultKey, ...headings.keys()]);
  await expect(page.locator('.chat-list > .chat-list-folder [data-session="alpha"] .chat-list-working > i')).toHaveCount(3);
  await expect(page.locator('[data-session="beta"] .chat-list-needs')).toHaveText("needs you");
  await expect(page.locator('[data-session="beta"] .chat-list-working')).toHaveCount(0);
  for (const width of [390, 1280]) {
    await page.setViewportSize({ width, height: 860 });
    const summaries = folders.locator(":scope > summary");
    await expect(summaries).toHaveCount(5);
    await page.mouse.move(width - 8, 16);
    await expect(summaries.locator(".chat-list-folder-new:visible")).toHaveCount(0);
    for (const heading of await summaries.all()) {
      await heading.hover();
      const plus = heading.locator(".chat-list-folder-new");
      await expect(plus).toBeVisible();
      await expect(summaries.locator(".chat-list-folder-new:visible")).toHaveCount(1);
      const row = await heading.evaluate(node => {
        const button = node.querySelector(".chat-list-folder-new").getBoundingClientRect();
        const first = node.querySelector(".chat-list-more, .chat-list-folder-new");
        const name = node.querySelector(".chat-list-folder-name");
        const right = name.getBoundingClientRect().right;
        return {
          left: button.left, right: button.right, first: first.getBoundingClientRect().left,
          nameRight: right, textRight: right - parseFloat(getComputedStyle(name).paddingInlineEnd),
          rowRight: node.getBoundingClientRect().right,
        };
      });
      expect(row.left).toBeGreaterThanOrEqual(0);
      expect(row.right).toBeLessThanOrEqual(width + 1);
      expect(Math.abs(row.rowRight - row.nameRight)).toBeLessThanOrEqual(1);
      expect(row.textRight).toBeLessThanOrEqual(row.first + 1);
    }
    await page.screenshot({ path: info.outputPath(`folders-${width}.png`) });
  }

  const newIn = key => page.locator(`.chat-list > .chat-list-folder[data-folder="${key}"] > summary .chat-list-folder-new`);
  const selectChat = id => page.locator(`.chat-list > .chat-list-folder [data-session="${id}"] .chat-list-name`).click();
  await expect(page.locator('.chat-list-group[data-category="pinned"]')).toBeVisible();
  await expect(page.getByText("Legacy category", { exact: true })).toHaveCount(0);
  await expect(folders.filter({ hasText: "Empty" })).toContainText("No chats yet");
  await expect(folders.filter({ hasText: "Missing" }).locator("summary")).toHaveAttribute("title", "The drive is unavailable.");
  await newIn(headingKey(missing)).locator("..").hover();
  await newIn(headingKey(missing)).click();
  await expect(folders.filter({ hasText: "Missing" })).toContainText("The drive is unavailable.");
  await selectChat("own");
  await folderLine.press("Enter");
  await expect(folderMenu.getByRole("button", { name: /Beta/ })).toBeVisible();
  await expect(folderMenu.getByRole("button", { name: /Legacy category/ })).toHaveCount(0);
  await page.screenshot({ path: info.outputPath("folder-line-1280.png") });
  await folderMenu.getByRole("button", { name: /Beta/ }).press("Enter");
  const move = page.locator('[data-card="confirm"]');
  await expect(move).toContainText("notes.txt");
  await page.screenshot({ path: info.outputPath("move-card-1280.png") });
  await move.getByRole("button", { name: "Move", exact: true }).press("Enter");
  await expect(folderLine).toHaveAccessibleName("Folder: Beta");
  await selectChat("alpha");
  await folderLine.press("Enter");
  await folderMenu.getByRole("button", { name: /Empty/ }).press("Enter");
  await expect(page.getByText("Wait for this chat's run to finish.", { exact: true })).toBeVisible();
  await page.keyboard.press("Escape");
  const open = async (button, n) => {
    if (await button.evaluate(node => node.matches(".chat-list-folder-new"))) await button.locator("..").hover();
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
  const choose = async () => {
    await folderLine.click();
    await folderMenu.getByRole("button", { name: "Choose folder…", exact: true }).click();
  };
  await expect(page.locator(".chat-list-top-actions").getByText("Choose folder…", { exact: true })).toHaveCount(0);
  await choose();
  const chosenFolder = folders.filter({ has: page.locator(".chat-list-folder-name", { hasText: "Chosen" }) });
  await expect(chosenFolder.locator('[data-session="created-4"].selected')).toBeVisible();
  await page.screenshot({ path: info.outputPath("chosen-empty-folder-1280.png") });
  await chosenFolder.locator("summary").hover();
  await chosenFolder.getByRole("button", { name: "Chosen folder menu" }).press("Enter");
  const headingMenu = chosenFolder.locator(".chat-list-row-menu");
  await expect(headingMenu.getByRole("button")).toHaveText(["Open in Explorer", "Remove from list"]);
  await page.screenshot({ path: info.outputPath("heading-menu-1280.png") });
  await headingMenu.getByRole("button", { name: "Remove from list" }).press("Enter");
  await expect(chosenFolder).toHaveCount(0);
  await expect(folderLine).toHaveAccessibleName("Folder: Chosen");
  expect(sessions["created-4"].workspace_dir).toBe(chosen);
  await choose();
  await expect(chosenFolder.locator('[data-session="created-4"].selected')).toBeVisible();
  await selectChat("alpha");
  await expect(folders.filter({ hasText: "Empty" })).toBeVisible();
  expect(requests.map(request => request.folder || "")).toEqual([alpha, "", beta, ""]);
  expect(requests.every(request => request.connection_id === undefined)).toBe(true);
  pickedFolder = rejected;
  await choose();
  await expect(page.locator(".chat-folder-status")).toHaveText("Folder is unavailable");
  await expect(folders.filter({ hasText: "Unavailable" })).toHaveCount(0);
  pickerError = "Windows could not open the folder dialog";
  await choose();
  await expect(page.locator(".chat-folder-status")).toHaveText(pickerError);
  const beforeCancel = await folderLine.getAttribute("aria-label");
  const beforeStatus = await page.locator(".chat-folder-status").textContent();
  pickerError = "";
  pickedFolder = "";
  const response = page.waitForResponse(result => result.url().endsWith("/api/folder-picker"));
  await choose();
  expect((await response).ok()).toBe(true);
  await expect(folderLine).toHaveAttribute("aria-label", beforeCancel);
  await expect(page.locator(".chat-folder-status")).toHaveText(beforeStatus);
  expect(requests).toHaveLength(4);
});
