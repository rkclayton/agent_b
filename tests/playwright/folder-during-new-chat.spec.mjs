import { expect, test } from "@playwright/test";
import { mkdir, mkdtemp } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { start } from "../ui-harness.mjs";

// On a first start the page is still making the first chat when the folder is chosen.
test("a folder chosen while a chat is being made still gets its chat", async ({}) => {
  test.setTimeout(120_000);
  const root = await mkdtemp(join(tmpdir(), "agentb-folder-"));
  const folder = join(root, "fixture-repo");
  await mkdir(folder);
  const f = await start({ exe: process.env.AGENTB_TEST_EXE, appRoot: resolve("."), data: join(root, "data") });
  try {
    const page = await f.context.newPage();
    const asked = [];
    await page.route("**/api/folder-picker", route => route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ path: folder }) }));
    await page.route("**/api/sessions", async route => {
      asked.push(JSON.parse(route.request().postData() || "{}"));
      if (asked.length === 1) await new Promise(done => setTimeout(done, 2500));
      await route.continue();
    });
    await page.goto(f.base + "/chat?setup=skip");
    const [started] = Object.keys(f.initial.sessions);
    await page.locator("#chat-task").fill("a first message");
    await page.locator("#chat-task").press("Enter");
    await expect.poll(async () => (await f.getState()).sessions[started]?.turn_count ?? 1).toBeGreaterThan(0);
    await page.locator(".chat-list-new").click();
    await expect.poll(() => asked.length).toBe(1);
    await page.locator(".chat-folder-fixed").click();
    await page.locator(".chat-folder-menu").getByRole("button", { name: "Choose folder…", exact: true }).click();
    await expect(page.locator(".chat-folder-choices").getByRole("button", { name: /Folder.*fixture-repo/ })).toBeVisible({ timeout: 15000 });
    const selected = page.locator(".chat-list > .chat-list-folder").filter({ has: page.getByText("fixture-repo", { exact: true }) }).locator(".chat-list-row.selected");
    await expect(selected).toBeVisible();
    expect(asked.map(body => body.folder || "")).toEqual([""]);
  } finally { await f.stop(); }
});
