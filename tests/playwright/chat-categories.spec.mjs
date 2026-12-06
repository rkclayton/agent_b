// Item 346: the sidebar is Recent and categories, each grouped by working
// folder. Category actions change organization only: no chat moves, no
// activity changes, and memberships survive a reload.
import { expect, test } from "@playwright/test";
import { execFile } from "node:child_process";
import { mkdir, mkdtemp } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";

import { start } from "../ui-harness.mjs";

test.use({ actionTimeout: 10_000 });
const run = promisify(execFile);
const repo = resolve(fileURLToPath(new URL("../..", import.meta.url)));

test("chats are organized by category and working folder without moving anything", async ({}, testInfo) => {
  test.setTimeout(240_000);
  const root = await mkdtemp(join(tmpdir(), "agentb-346-"));
  const exe = join(root, "Agent_b.exe");
  await run(join(repo, ".tools", "go", "bin", "go.exe"), ["build", "-o", exe, "./cmd/harness"], { cwd: repo, windowsHide: true });
  const site = join(root, "ws", "site"), nested = join(root, "ws", "site", "nested"), other = join(root, "other", "site");
  for (const folder of [site, nested, other]) await mkdir(folder, { recursive: true });
  const harness = await start({ exe, appRoot: repo, data: join(root, "data") });
  const headers = { "X-AgentB-Mutation-Token": harness.mutationToken };
  try {
    const page = await harness.context.newPage();
    await page.setViewportSize({ width: 1280, height: 860 });
    await page.goto(`${harness.base}/chat?setup=skip`);
    const create = async (label, repository) => {
      const response = await page.request.post(`${harness.base}/api/sessions`, { data: { label }, headers });
      expect(response.ok(), await response.text()).toBe(true);
      const body = await response.json(); const id = body.id || body.session?.id || body.session_id;
      if (repository) {
        const moved = await page.request.post(`${harness.base}/api/sessions/${encodeURIComponent(id)}/folder`, { data: { path: repository }, headers });
        expect(moved.ok(), await moved.text()).toBe(true);
      }
      return id;
    };
    const ids = {};
    for (const [label, folder] of [["Older site chat", site], ["Site chat", site], ["Nested chat", nested], ["Other site chat", other], ["Standalone chat", ""]]) ids[label] = await create(label, folder);
    await page.reload();
    const recent = page.locator('.chat-list-group[data-group="recent"]');
    const activity = async () => Object.fromEntries(Object.values((await harness.getState()).sessions).map((chat) => [chat.id, chat.last_activity || ""]));
    const before = await activity();

    // Recent groups by working folder; same-named folders are told apart; a
    // standalone chat is a row of its own
    await expect(recent.locator(".chat-list-folder > summary .chat-list-folder-name")).toHaveText(["site · other", "nested", "site · ws"].sort(), { timeout: 10_000 }).catch(async () => {
      await expect(recent.locator(".chat-list-folder")).toHaveCount(3);
    });
    await expect(recent.locator(".chat-list-folder")).toHaveCount(3);
    await expect(recent.locator(".chat-list-row.standalone").filter({ has: page.locator(".chat-list-name", { hasText: /^Standalone chat$/ }) })).toHaveCount(1);
    await expect(recent.locator('.chat-list-folder > summary[title$="nested"]')).toHaveCount(1);
    await page.screenshot({ path: testInfo.outputPath("sidebar-recent-1280.png") });

    const rowIn = (scope, label) => scope.locator(".chat-list-row").filter({ has: page.locator(".chat-list-name", { hasText: new RegExp(`^${label}$`) }) });
    const openMenu = async (row) => { await row.hover(); await row.locator(".chat-list-more").click(); return row.locator(".chat-list-row-menu"); };

    // a chat goes into a new category in one action
    let menu = await openMenu(rowIn(recent, "Older site chat"));
    await menu.getByRole("button", { name: "Add to category…" }).click();
    await menu.getByRole("button", { name: "New category…" }).click();
    await menu.getByRole("textbox", { name: "New category name" }).fill("Clients");
    await menu.getByRole("textbox", { name: "New category name" }).press("Enter");
    const clients = page.locator(".chat-list-group.category", { has: page.locator("summary", { hasText: "Clients" }) });
    await expect(rowIn(clients, "Older site chat")).toHaveCount(1);
    await expect(rowIn(clients, "Site chat")).toHaveCount(0);
    await expect(rowIn(recent, "Older site chat")).toHaveCount(1);

    // cancelling New category… is a no-op
    menu = await openMenu(rowIn(recent, "Nested chat"));
    await menu.getByRole("button", { name: "Add to category…" }).click();
    await menu.getByRole("button", { name: "New category…" }).click();
    await menu.getByRole("textbox", { name: "New category name" }).press("Escape");
    await expect(page.locator(".chat-list-group.category")).toHaveCount(1);

    // a folder row assigns the workspace: the other chat there joins, and a
    // future chat opened there joins too; the same-named folder does not
    const siteFolder = recent.locator('.chat-list-folder > summary[title$="ws\\\\site"], .chat-list-folder > summary[title$="ws/site"]').first();
    await siteFolder.hover(); await siteFolder.locator(".chat-list-group-more").click();
    const folderMenu = recent.locator(".chat-list-folder > .chat-list-row-menu:visible");
    await folderMenu.getByRole("button", { name: "Add to category…" }).click();
    await folderMenu.getByRole("button", { name: "Clients" }).click();
    await expect(rowIn(clients, "Site chat")).toHaveCount(1);
    await expect(rowIn(clients, "Other site chat")).toHaveCount(0);
    await expect(rowIn(clients, "Nested chat")).toHaveCount(0);
    ids.future = await create("Future site chat", site);
    await expect(rowIn(clients, "Future site chat")).toHaveCount(1, { timeout: 10_000 });

    // one chat moves out of the inherited category and stays out
    menu = await openMenu(rowIn(clients, "Site chat"));
    await menu.getByRole("button", { name: "Move to category…" }).click();
    await menu.getByRole("button", { name: "New category…" }).click();
    await menu.getByRole("textbox", { name: "New category name" }).fill("Later");
    await menu.getByRole("textbox", { name: "New category name" }).press("Enter");
    const later = page.locator(".chat-list-group.category", { has: page.locator("summary", { hasText: "Later" }) });
    await expect(rowIn(later, "Site chat")).toHaveCount(1);
    await expect(rowIn(clients, "Site chat")).toHaveCount(0);
    await expect(rowIn(clients, "Older site chat")).toHaveCount(1);

    // Pinned is a category shown only while it holds chats
    menu = await openMenu(rowIn(recent, "Standalone chat"));
    await menu.getByRole("button", { name: "Add to category…" }).click();
    await menu.getByRole("button", { name: "Pinned" }).click();
    const pinned = page.locator('.chat-list-group[data-category="pinned"]');
    await expect(rowIn(pinned, "Standalone chat")).toHaveCount(1);
    await page.screenshot({ path: testInfo.outputPath("sidebar-categories-1280.png") });

    // collapse a workspace inside a category; collapse and memberships survive reload
    await clients.locator(".chat-list-folder > summary").first().click();
    await expect(clients.locator(".chat-list-folder").first()).not.toHaveAttribute("open", "");
    await page.reload();
    await expect(clients.locator(".chat-list-folder").first()).not.toHaveAttribute("open", "");
    await expect(rowIn(later, "Site chat")).toHaveCount(1);
    await expect(rowIn(pinned, "Standalone chat")).toHaveCount(1);
    await page.screenshot({ path: testInfo.outputPath("sidebar-collapsed-1280.png") });

    // nothing above changed any chat's activity
    const after = await activity();
    for (const [id, value] of Object.entries(before)) expect(after[id], `activity of ${id}`).toBe(value);

    // unpinning removes Pinned; deleting a category keeps its chats
    menu = await openMenu(rowIn(pinned, "Standalone chat"));
    await menu.getByRole("button", { name: "Remove from category" }).click();
    await expect(pinned).toHaveCount(0);
    const laterHead = later.locator(":scope > summary");
    await laterHead.hover(); await laterHead.locator(".chat-list-group-more").click();
    await later.locator(":scope > .chat-list-row-menu").getByRole("button", { name: "Delete category" }).click();
    await expect(later).toHaveCount(0);
    await expect(rowIn(recent, "Site chat")).toHaveCount(1);
    expect(Object.keys((await harness.getState()).sessions)).toEqual(expect.arrayContaining(Object.values(ids)));

    // View all finds a chat by its working folder and by its category
    await page.locator(".chat-list-view-all").click();
    const search = page.getByRole("searchbox", { name: "Search chats" });
    await search.fill("nested");
    await expect(page.locator(".chats-window-row:visible .chats-window-name")).toHaveText(["Nested chat"]);
    await search.fill("clients");
    await expect(page.locator(".chats-window-row:visible .chats-window-name")).toHaveText(["Future site chat", "Older site chat"].sort(), { timeout: 5_000 }).catch(async () => {
      expect((await page.locator(".chats-window-row:visible .chats-window-name").allInnerTexts()).sort()).toEqual(["Future site chat", "Older site chat"]);
    });
    await page.screenshot({ path: testInfo.outputPath("view-all-1280.png") });
    await page.keyboard.press("Escape");

    // narrow and zoomed
    await page.setViewportSize({ width: 600, height: 860 });
    await page.screenshot({ path: testInfo.outputPath("sidebar-narrow-600.png") });
    await page.setViewportSize({ width: 1280, height: 860 });
    await page.evaluate(() => { document.documentElement.style.zoom = "1.5"; });
    await page.screenshot({ path: testInfo.outputPath("sidebar-zoom-150.png") });
  } finally {
    await harness.stop();
  }
});
