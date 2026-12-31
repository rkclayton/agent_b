import { expect, test } from "@playwright/test";
import { chat, servePage } from "../page-fixture.mjs";

test("Default names the built-in folder and distinguishes a project named Default", async ({ browser }, info) => {
  const now = "2026-12-28T20:00:00Z";
  const project = "C:/Projects/Default", projectKey = project.toLowerCase();
  const connections = [{ id: "fixture", label: "Local model", model: "Local model" }];
  const sessions = Object.fromEntries([
    chat("default-chat", { label: "Lake weekend", workspace: "", scratch: true, history_total: 4, last_activity: now }),
    chat("project-chat", { label: "Studio checklist", workspace: project, history_total: 4, last_activity: now }),
    ...["January receipts", "Garden plans", "Book list"].map((label, i) =>
      chat(`demo-${i}`, { label, workspace: "", scratch: true, history_total: 2, last_activity: now })),
  ].map(item => [item.id, item]));
  const fixture = await servePage({
    selected: "default-chat",
    state: {
      sessions, active: "default-chat", connections,
      config: { agents: [{ name: "agent_b", b: "fixture", toolset: [] }], connections },
      profiles: { active: "Alex", names: ["Alex"] },
    },
    tree: {
      categories: [], workspace_headings: [{ key: projectKey, path: project }],
      chats: Object.values(sessions).map(item => ({ id: item.id, name: item.label })),
    },
    api: {
      "/api/devices": { pc_name: "Studio-PC", devices: [{ name: "Alex’s phone" }] },
      "/api/files/captures/review": { kinds_on: Boolean(process.env.AGENTB_DEFAULT_SITE_CAPTURE), needs_review: 1 },
    },
  });
  const contexts = [];
  const open = async (size, scale = 1) => {
    const context = await browser.newContext({ viewport: size, deviceScaleFactor: scale, colorScheme: "dark" });
    contexts.push(context);
    await context.route("**/api/chats/tree", route => {
      if (route.request().method() !== "POST") return route.fallback();
      const body = route.request().postDataJSON();
      if (body.action !== "workspace-move-preview") return route.fulfill({ json: {} });
      return route.fulfill({ json: {
        name: sessions[body.id].label, from: body.id === "default-chat" ? "Default" : project,
        to: body.workspace ? project : "Default", from_default: body.id === "default-chat",
        to_default: !body.workspace, count: 0, bytes: 0, token: "fixture-plan",
      } });
    });
    const page = await context.newPage();
    await page.goto(fixture.url);
    return page;
  };
  try {
    const page = await open({ width: 1280, height: 860 });
    const headings = page.locator(".chat-list-folder > summary .chat-list-folder-name");
    const line = page.locator(".chat-folder-fixed"), menu = page.locator(".chat-folder-menu");
    await expect(headings).toHaveText(["Default", "Default · Projects"]);
    await expect(line).toHaveAccessibleName("Folder: Default");
    await line.click();
    await expect(menu.getByRole("button", { name: "Default", exact: true })).toBeVisible();
    await expect(menu.getByRole("button", { name: /Default · Projects/ })).toBeVisible();
    await page.screenshot({ path: info.outputPath("default-folder-menu-1280.png") });
    await menu.getByRole("button", { name: /Default · Projects/ }).click();
    const move = page.locator('[data-card="confirm"]');
    await expect(move).toContainText("Default · Projects");
    await expect(move).not.toContainText("Files stay in the original project folder.");
    await page.keyboard.press("Escape");
    await page.locator('.chat-list > .chat-list-folder [data-session="project-chat"] .chat-list-name').click();
    await expect(line).toHaveAccessibleName("Folder: Default · Projects");
    await line.click();
    await menu.getByRole("button", { name: "Default", exact: true }).click();
    await expect(move).toContainText("Default · Projects");
    await expect(move).toContainText("Files stay in the original project folder.");
    await page.keyboard.press("Escape");
    await page.getByRole("button", { name: "Search chats", exact: true }).click();
    await expect(page.locator('.chats-window [data-session="default-chat"] .chats-window-folder')).toHaveText("Default");
    await expect(page.locator('.chats-window [data-session="project-chat"] .chats-window-folder')).toHaveText("Default · Projects");
    if (process.env.AGENTB_DEFAULT_SITE_CAPTURE) {
      const website = await open({ width: 1920, height: 1200 }, 2);
      await expect(website.locator(".chat-list-folder > summary .chat-list-folder-name").first()).toHaveText("Default");
      const row = website.locator('.chat-list > .chat-list-folder [data-session="default-chat"]');
      await row.hover();
      await row.locator(".chat-list-more").click();
      await expect(website.locator(".chat-list-row-menu:not([hidden])")).toBeVisible();
      await website.screenshot({ path: `${process.env.AGENTB_DEFAULT_SITE_CAPTURE}/help-chat-menu-1920-2x.png` });
    }
  } finally {
    await Promise.all(contexts.map(context => context.close()));
    await fixture.close();
  }
});
